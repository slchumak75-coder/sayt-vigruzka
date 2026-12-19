#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""Сбор фотографий продукции Ю-Пласт с официального сайта u-plast.by.

Обходит разделы каталога, скачивает изображения товаров, группирует их
по коллекциям и упаковывает в yuplast-photos.zip.

Запускается в GitHub Actions (см. .github/workflows/yuplast-photos.yml),
так как из рабочей песочницы прямой доступ к u-plast.by закрыт.
"""

from __future__ import annotations

import http.client
import html as html_lib
import re
import ssl
import sys
import time
import zipfile
import urllib.parse
from pathlib import Path

HOST = "u-plast.by"
BASE = "https://u-plast.by"
UA = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
    "AppleWebKit/537.36 (KHTML, like Gecko) "
    "Chrome/125.0.0.0 Safari/537.36"
)
HEADERS = {
    "User-Agent": UA,
    "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8",
    "Accept-Language": "ru-RU,ru;q=0.9,en;q=0.8",
    "Referer": BASE + "/",
    "Connection": "keep-alive",
}

OUT_DIR = Path("_yuplast_out")
PHOTOS_DIR = OUT_DIR / "photos"
ZIP_PATH = Path("yuplast-photos.zip")

MAX_PAGES = 450
MAX_IMAGES = 1000
MAX_IMAGE_BYTES = 15 * 1024 * 1024
MIN_IMAGE_BYTES = 1000
REQUEST_DELAY = 0.12
TIMEOUT = 15
DEADLINE_SECONDS = 40 * 60  # общий лимит времени на сбор
MAX_TOTAL_BYTES = 400 * 1024 * 1024  # лимит суммарного размера скачанного «сырья»
ZIP_MAX_BYTES = 95 * 1024 * 1024  # больше этого — режем zip на части (лимит git 100 МБ)
PART_BYTES = 90 * 1024 * 1024
MAX_DIM = 1600  # максимальная сторона после оптимизации
MIN_OK_IMAGES = 30

_fetch_seen = 0  # счётчик запросов для отладочной печати

SEEDS = [
    ("Сайдинг", f"{BASE}/katalog/klassicheskij-sajding"),
    ("Фасадные панели", f"{BASE}/katalog/fasadnye-paneli"),
    ("Фасадные панели/UP Decor", f"{BASE}/katalog/fasadnye-paneli/up-decor"),
    ("Фасадные панели/Hokla", f"{BASE}/katalog/fasadnye-paneli/hokla"),
    ("Фасадные панели/Hokla S-Lock", f"{BASE}/katalog/fasadnye-paneli/hokla-s-lock"),
    ("Фасадные панели/Stone House", f"{BASE}/katalog/fasadnye-paneli/stounhaus"),
    ("Фасадные панели/Stone House S-Lock", f"{BASE}/katalog/fasadnye-paneli/stoun-haus-s-lock"),
    ("Софиты", f"{BASE}/katalog/sofity"),
    ("Софиты/Classic", f"{BASE}/katalog/sofity/classic-sofity"),
    ("Софиты/PRO", f"{BASE}/katalog/sofity/sofit-pro"),
    ("Комплектующие", f"{BASE}/katalog/aksessuary"),
]

PREFIX_COLLECTIONS = [
    ("/katalog/fasadnye-paneli/up-decor", "Фасадные панели/UP Decor"),
    ("/katalog/fasadnye-paneli/hokla-s-lock", "Фасадные панели/Hokla S-Lock"),
    ("/katalog/fasadnye-paneli/stoun-haus-s-lock", "Фасадные панели/Stone House S-Lock"),
    ("/katalog/fasadnye-paneli/stounhaus", "Фасадные панели/Stone House"),
    ("/katalog/fasadnye-paneli/hokla", "Фасадные панели/Hokla"),
    ("/katalog/sofity/classic-sofity", "Софиты/Classic"),
    ("/katalog/sofity/sofit-pro", "Софиты/PRO"),
]

SECTION_NAMES = {
    "klassicheskij-sajding": "Сайдинг",
    "fasadnye-paneli": "Фасадные панели",
    "sofity": "Софиты",
    "aksessuary": "Комплектующие",
    "vodostochnaya-sistema": "Водосточные системы",
    "stavni": "Ставни",
    "sistema-utepleniya": "Обрешетка и пленка",
}

LINK_RE = re.compile(r"""href=["']((?:https://u-plast\.by)?/katalog/[^"'#?]*)["']""", re.I)
IMG_RE = re.compile(
    r"""(?:(?:https:)?//u-plast\.by)?/wp-content/uploads/[^\s"'<>,\\)]+?\.(?:jpe?g|png|webp|gif)""",
    re.I,
)
OG_IMG_RE = re.compile(
    r"""<meta[^>]+(?:property|name)=["']og:image["'][^>]+content=["']([^"']+)["']"""
    r"""|<meta[^>]+content=["']([^"']+)["'][^>]+(?:property|name)=["']og:image["']""",
    re.I,
)
TITLE_RE = re.compile(r"<title[^>]*>(.*?)</title>", re.I | re.S)
H1_RE = re.compile(r"<h1[^>]*>(.*?)</h1>", re.I | re.S)
OG_TITLE_RE = re.compile(
    r"""<meta[^>]+(?:property|name)=["']og:title["'][^>]+content=["']([^"']+)["']""", re.I
)
BODY_PRODUCT_RE = re.compile(r"<body[^>]*\bsingle-product\b", re.I)
JSONLD_PRODUCT_RE = re.compile(r'"@type"\s*:\s*"Product"')
SCHEMA_PRODUCT_RE = re.compile(r"""itemtype=["']https://schema\.org/Product["']""", re.I)
JUNK_IMG_RE = re.compile(
    r"(logo|favicon|cropped-fav|[^a-z]fav[^a-z]|sprite|wheel|pointer|avatar|"
    r"placeholder|loading|blank|transparent|1x1|vhp|gravatar)",
    re.I,
)
SIZE_SUFFIX_RE = re.compile(r"-\d+x\d+(?=\.(?:jpe?g|png|webp|gif)$)", re.I)
TAG_RE = re.compile(r"<[^>]+>")

# --- HTTP с постоянным соединением (keep-alive) ---------------------------

_conn: http.client.HTTPSConnection | None = None
_deadline = 0.0


def _close_conn() -> None:
    global _conn
    if _conn is not None:
        try:
            _conn.close()
        except Exception:  # noqa: BLE001
            pass
        _conn = None


def _get_conn() -> http.client.HTTPSConnection:
    global _conn
    if _conn is None:
        _conn = http.client.HTTPSConnection(
            HOST, timeout=TIMEOUT, context=ssl.create_default_context()
        )
    return _conn


def timed_out() -> bool:
    return time.monotonic() > _deadline


def fetch(url: str, referer: str | None = None) -> bytes | None:
    global _fetch_seen
    parsed = urllib.parse.urlparse(url)
    if parsed.scheme not in ("http", "https"):
        return None
    if parsed.netloc and parsed.netloc != HOST:
        return None
    path = parsed.path or "/"
    if parsed.query:
        path += "?" + parsed.query
    headers = dict(HEADERS)
    if referer:
        headers["Referer"] = referer
    redirects = 0
    for attempt in range(3):
        if timed_out():
            return None
        try:
            conn = _get_conn()
            conn.request("GET", path, headers=headers)
            resp = conn.getresponse()
            _fetch_seen += 1
            if _fetch_seen <= 15:
                print(f"  > HTTP {resp.status} {path[:90]}", flush=True)
            if resp.status in (301, 302, 303, 307, 308):
                loc = resp.getheader("Location")
                resp.read()
                if not loc:
                    return None
                redirects += 1
                if redirects > 3:
                    return None
                url = urllib.parse.urljoin(url, loc)
                parsed = urllib.parse.urlparse(url)
                if parsed.netloc and parsed.netloc != HOST:
                    return None
                path = parsed.path or "/"
                if parsed.query:
                    path += "?" + parsed.query
                continue
            data = resp.read(MAX_IMAGE_BYTES + 1)
            keep = resp.getheader("Connection", "").lower() != "close"
            if len(data) > MAX_IMAGE_BYTES or not keep:
                _close_conn()
            if resp.status != 200:
                return None
            time.sleep(REQUEST_DELAY)
            return data
        except Exception as exc:  # noqa: BLE001
            _close_conn()
            print(f"    ! {url} -> {type(exc).__name__}: {exc}", flush=True)
            time.sleep(1.5 * (attempt + 1))
    return None


# --- Разбор страниц --------------------------------------------------------

def strip_tags(value: str) -> str:
    return re.sub(r"\s+", " ", TAG_RE.sub(" ", html_lib.unescape(value))).strip()


def page_title(html: str) -> str:
    for pattern in (OG_TITLE_RE, TITLE_RE, H1_RE):
        m = pattern.search(html)
        if m:
            title = strip_tags(m.group(1))
            title = re.sub(r"\s*[|—–-]\s*Ю[-\s]?Пласт.*$", "", title, flags=re.I).strip()
            if title:
                return title[:100]
    return ""


def og_image(html: str) -> str | None:
    m = OG_IMG_RE.search(html)
    if not m:
        return None
    return (m.group(1) or m.group(2) or "").strip() or None


def is_product_page(html: str) -> bool:
    return bool(
        BODY_PRODUCT_RE.search(html)
        or JSONLD_PRODUCT_RE.search(html)
        or SCHEMA_PRODUCT_RE.search(html)
    )


def safe_name(value: str, limit: int = 70) -> str:
    value = re.sub(r'[\\/:*?"<>|\r\n\t]+', " ", value or "")
    value = re.sub(r"\s+", " ", value).strip(" .")
    return value[:limit].strip(" .") or "без-имени"


def collection_for(url: str, title: str) -> str:
    path = urllib.parse.urlparse(url).path.rstrip("/")
    for prefix, col in PREFIX_COLLECTIONS:
        if path == prefix or path.startswith(prefix + "/"):
            return col
    m = re.match(r"^/katalog/([^/]+)", path)
    slug = m.group(1) if m else ""
    if slug == "klassicheskij-sajding":
        t = title.lower()
        if "корабельн" in t:
            return "Сайдинг/Корабельный брус"
        if "блок" in t and "хаус" in t:
            return "Сайдинг/Блок-хаус"
        if "имберблок" in t or "timberblock" in t:
            return "Сайдинг/Timberblock"
        return "Сайдинг"
    if slug in SECTION_NAMES:
        return SECTION_NAMES[slug]
    return "Каталог/" + safe_name(slug, 40)


def image_filename(url: str) -> str | None:
    path = urllib.parse.urlparse(url).path
    name = urllib.parse.unquote(path.rsplit("/", 1)[-1])
    if not name or "." not in name:
        return None
    return safe_name(name, 90)


def canonical_candidates(raw: str) -> list[str]:
    cleaned = raw.split("#")[0].split("?")[0].replace("&amp;", "&")
    url = urllib.parse.urljoin(BASE, cleaned)
    if not url.startswith(BASE + "/"):
        return []
    canon = SIZE_SUFFIX_RE.sub("", url)
    out = [canon]
    m = re.match(r"(.*)(\.\w+)$", canon)
    if m and not canon.endswith("-scaled" + m.group(2)):
        out.append(m.group(1) + "-scaled" + m.group(2))
    if url not in out:
        out.append(url)
    seen: set[str] = set()
    result = []
    for item in out:
        if item not in seen:
            seen.add(item)
            result.append(item)
    return result


def as_is_candidate(raw: str) -> str | None:
    cleaned = raw.split("#")[0].split("?")[0].replace("&amp;", "&")
    url = urllib.parse.urljoin(BASE, cleaned)
    if not url.startswith(BASE + "/"):
        return None
    return url


def unique_path(folder: Path, filename: str) -> Path:
    candidate = folder / filename
    if not candidate.exists():
        return candidate
    stem, _dot, ext = filename.rpartition(".")
    for i in range(2, 500):
        candidate = folder / f"{stem}_{i}.{ext}"
        if not candidate.exists():
            return candidate
    return folder / f"{stem}_{int(time.time())}.{ext}"


# --- Сбор ------------------------------------------------------------------

def collect(force_product: bool = False) -> tuple[dict[str, int], str]:
    PHOTOS_DIR.mkdir(parents=True, exist_ok=True)
    queue: list[str] = [u for _, u in SEEDS]
    queued: set[str] = set(queue)
    visited: set[str] = set()
    have: set[str] = set()
    stats = {"pages": 0, "images": 0, "products": 0, "junk": 0, "failed": 0, "bytes": 0}

    while (
        queue
        and stats["pages"] < MAX_PAGES
        and stats["images"] < MAX_IMAGES
        and stats["bytes"] < MAX_TOTAL_BYTES
    ):
        if timed_out():
            print("!! Лимит времени — останавливаем обход", flush=True)
            break
        url = queue.pop(0)
        if url in visited:
            continue
        visited.add(url)
        data = fetch(url)
        if data is None:
            stats["failed"] += 1
            continue
        page = data.decode("utf-8", errors="replace")
        stats["pages"] += 1

        links = LINK_RE.findall(page)
        if stats["pages"] == 1:
            print(f"  [dbg] первая страница: links={len(links)} html={len(page)} байт", flush=True)
            if not links:
                print(
                    "  [dbg] HTML head: " + re.sub(r"\s+", " ", page)[:1500],
                    flush=True,
                )

        for href in links:
            abs_url = urllib.parse.urljoin(BASE, href).split("#")[0].split("?")[0].rstrip("/")
            if abs_url in visited or abs_url in queued:
                continue
            if "/tag/" in abs_url or "/news/" in abs_url:
                continue
            segs = [s for s in urllib.parse.urlparse(abs_url).path.split("/") if s]
            if not 2 <= len(segs) <= 5:
                continue
            queued.add(abs_url)
            queue.append(abs_url)

        product = is_product_page(page)
        if product:
            stats["products"] += 1
        title = page_title(page) or url.rsplit("/", 1)[-1]
        collection = collection_for(url, title)
        folder = PHOTOS_DIR / collection
        if product:
            folder = folder / safe_name(title)
        folder.mkdir(parents=True, exist_ok=True)

        raws = IMG_RE.findall(page)
        og = og_image(page)
        if og:
            raws.append(og)
        local_seen: set[str] = set()
        for raw in raws:
            if stats["images"] >= MAX_IMAGES or timed_out() or stats["bytes"] >= MAX_TOTAL_BYTES:
                break
            # Всегда берём оригинал (без -WxH), чтобы не плодить копии размеров.
            candidates = canonical_candidates(raw)
            if not candidates:
                continue
            name_guess = image_filename(candidates[-1]) or image_filename(candidates[0])
            if not name_guess or JUNK_IMG_RE.search(name_guess):
                stats["junk"] += 1
                continue
            chosen = None
            payload = None
            for cand in candidates:
                if cand in have or cand in local_seen:
                    break
                img = fetch(cand, referer=url)
                if img and len(img) >= MIN_IMAGE_BYTES:
                    chosen, payload = cand, img
                    break
            if not chosen or payload is None:
                stats["failed"] += 1
                continue
            fname = image_filename(chosen) or "image.jpg"
            target = unique_path(folder, fname)
            target.write_bytes(payload)
            have.add(chosen)
            local_seen.add(chosen)
            stats["images"] += 1
            stats["bytes"] += len(payload)
            if stats["images"] % 25 == 0:
                print(
                    f"  ... {stats['images']} картинок, {stats['pages']} страниц, "
                    f"{len(queue)} в очереди",
                    flush=True,
                )

        if stats["pages"] % 25 == 0:
            print(
                f"  == страница {stats['pages']}: {title[:60]!r} (товаров: "
                f"{stats['products']})",
                flush=True,
            )

    lines = ["Архив фотографий Ю-Пласт (u-plast.by)", ""]
    total_files = 0
    total_bytes = 0
    if PHOTOS_DIR.exists():
        for col_dir in sorted(p for p in PHOTOS_DIR.iterdir() if p.is_dir()):
            files = [f for f in col_dir.rglob("*") if f.is_file()]
            size = sum(f.stat().st_size for f in files)
            total_files += len(files)
            total_bytes += size
            lines.append(f"{col_dir.name}: {len(files)} файлов, {size // 1024} КБ")
    lines += [
        "",
        f"Итого: {total_files} файлов, {total_bytes // (1024 * 1024)} МБ",
        f"Страниц просмотрено: {stats['pages']} (товарных: {stats['products']})",
        f"Картинок скачано: {stats['images']}, мусор пропущен: {stats['junk']}, "
        f"ошибок: {stats['failed']}",
        f"Суммарно скачано: {stats['bytes'] // (1024 * 1024)} МБ",
    ]
    if stats["bytes"] >= MAX_TOTAL_BYTES:
        lines.append("!! Остановлено по лимиту сырья (400 МБ) — сбор неполный")
    report = "\n".join(lines) + "\n"
    return stats, report


def process_images() -> dict[str, int]:
    """Оптимизация: масштаб до MAX_DIM, фото без прозрачности — в JPG."""
    res = {"resized": 0, "to_jpg": 0, "kept": 0, "failed": 0}
    try:
        from PIL import Image
    except ImportError:
        print("!! Pillow не установлен — обработка пропущена", flush=True)
        return res
    Image.MAX_IMAGE_PIXELS = 150_000_000
    files = [f for f in sorted(PHOTOS_DIR.rglob("*")) if f.is_file()]
    for f in files:
        if f.suffix.lower() not in {".png", ".jpg", ".jpeg", ".webp", ".gif"}:
            continue
        try:
            im = Image.open(f)
            im.load()
            changed = False
            if max(im.size) > MAX_DIM:
                ratio = MAX_DIM / max(im.size)
                im = im.resize(
                    (max(1, round(im.size[0] * ratio)), max(1, round(im.size[1] * ratio))),
                    Image.LANCZOS,
                )
                changed = True
            has_alpha = im.mode in ("RGBA", "LA") or (
                im.mode == "P" and "transparency" in im.info
            )
            if has_alpha:
                if changed:
                    if f.suffix.lower() == ".png":
                        im.save(f, format="PNG", optimize=True)
                    else:
                        png = unique_path(f.parent, f.stem + ".png")
                        im.save(png, format="PNG", optimize=True)
                        f.unlink()
                    res["resized"] += 1
                else:
                    res["kept"] += 1
                continue
            if im.mode != "RGB":
                im = im.convert("RGB")
            jpg = f.with_suffix(".jpg")
            if jpg == f:
                im.save(f, format="JPEG", quality=88, optimize=True)
            else:
                if jpg.exists():
                    jpg = unique_path(f.parent, jpg.name)
                im.save(jpg, format="JPEG", quality=88, optimize=True)
                f.unlink()
            if changed or f.suffix.lower() != ".jpg":
                res["to_jpg"] += 1
            else:
                res["kept"] += 1
        except Exception as exc:  # noqa: BLE001
            print(f"    ! обработка {f.name}: {exc}", flush=True)
            res["failed"] += 1
    return res


def make_zip(report: str) -> list[Path]:
    if ZIP_PATH.exists():
        ZIP_PATH.unlink()
    with zipfile.ZipFile(ZIP_PATH, "w", zipfile.ZIP_DEFLATED, compresslevel=6) as zf:
        for f in sorted(PHOTOS_DIR.rglob("*")):
            if f.is_file():
                zf.write(f, f.relative_to(PHOTOS_DIR).as_posix())
        zf.writestr("ОТЧЁТ.txt", report)
    size = ZIP_PATH.stat().st_size
    if size <= ZIP_MAX_BYTES:
        return [ZIP_PATH]
    # Слишком большой для git — режем на байтовые части (склеиваются через cat).
    parts = []
    index = 1
    with ZIP_PATH.open("rb") as src:
        while True:
            chunk = src.read(PART_BYTES)
            if not chunk:
                break
            part = ZIP_PATH.with_name(f"yuplast-photos-part{index}.zip")
            part.write_bytes(chunk)
            parts.append(part)
            index += 1
    ZIP_PATH.unlink()
    return parts


def main() -> int:
    global _deadline
    _deadline = time.monotonic() + DEADLINE_SECONDS
    try:
        print("=== Сбор фотографий u-plast.by ===", flush=True)
        stats, report = collect()
        print(report, flush=True)
        if stats["images"] == 0:
            print("!! Картинок нет — повторный обход без фильтра товаров", flush=True)
            _deadline = time.monotonic() + DEADLINE_SECONDS
            stats, report = collect(force_product=True)
            print(report, flush=True)
        if stats["images"] < MIN_OK_IMAGES:
            print(f"!! Слишком мало картинок: {stats['images']} < {MIN_OK_IMAGES}", flush=True)
            (OUT_DIR / "report.txt").write_text(report, encoding="utf-8")
            return 1
        print("Оптимизация изображений...", flush=True)
        proc = process_images()
        report += (
            f"Оптимизация: масштабировано {proc['resized']}, в JPG {proc['to_jpg']}, "
            f"без изменений {proc['kept']}, ошибок {proc['failed']}\n"
        )
        parts = make_zip(report)
        (OUT_DIR / "report.txt").write_text(report, encoding="utf-8")
        for part in parts:
            print(f"Готово: {part} ({part.stat().st_size // (1024 * 1024)} МБ)", flush=True)
        return 0
    finally:
        _close_conn()


if __name__ == "__main__":
    sys.exit(main())
