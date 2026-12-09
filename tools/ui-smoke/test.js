/* Смоук-тест веб-интерфейса в jsdom с мок-API.
 * Проверяет: инициализацию, рендер26 столбцов, загрузку файла,
 * предпросмотр, конвертацию, добавление правила. */
"use strict";
const { JSDOM } = require("jsdom");
const fs = require("fs");
const path = require("path");

const webDir = path.join(__dirname, "..", "..", "internal", "server", "web");
const html = fs.readFileSync(path.join(webDir, "index.html"), "utf8");
const appJs = fs.readFileSync(path.join(webDir, "app.js"), "utf8");

const KEYS = [
  "parentid_name1", "name", "vendor_code", "brand", "price",
  "price_recommended", "price_wholesale", "warehouse_all", "delivery",
  "barcode", "country", "description_short", "description",
  "prop_warranty", "prop_quantity_min", "prop_length", "prop_width",
  "prop_height", "prop_weight_gross", "prop_unit", "prop_manufacturer",
  "prop_importer", "prop_promo_price", "prop_promo_date_finish",
  "media_img", "media_video",
];
const columns = KEYS.map((k, i) => ({
  id: i + 1, key: k, description: "описание " + k, asText: k === "barcode",
}));
const mapping = {
  version: 1,
  options: {
    headerRow: 1, explanations: true, fractionAsText: true,
    decimals: "auto", stopAtEmptyRow: true, sheet: "", targetSheet: "data",
  },
  columns: columns.map((c) => ({
    id: c.id, rules: [{ type: "eq", value: c.key }],
    sourceIndex: 0, default: "", asText: null,
  })),
};
const resolution = columns.map((c) => ({
  id: c.id, sourceIndex: c.id, matchedBy: "равно: " + c.key,
}));
const rawRow = KEYS.map((k, i) => (i === 0 ? "Категория" : "значение" + i));
const parseResp = {
  filename: "тест.xlsx", sheets: ["data"], sheet: "data",
  firstRows: [KEYS.slice(), rawRow, rawRow],
  headers: KEYS.slice(), width: 26, rowCount: 2,
  resolution, warnings: [],
};
const previewResp = {
  headers: KEYS.slice(),
  rows: [KEYS.map((k, i) => "v" + i), KEYS.map((k, i) => "w" + i)],
  rowCount: 2, skipped: 0, warnings: ["тестовое предупреждение"],
};

let fetchLog = [];
const fetchMock = async (url, opts) => {
  fetchLog.push(url);
  let data;
  if (url === "/api/defaults") {
    data = { columns, mapping: JSON.parse(JSON.stringify(mapping)) };
  } else if (url === "/api/parse") data = parseResp;
  else if (url === "/api/preview") data = previewResp;
  else if (url === "/api/convert") {
    return {
      ok: true, status: 200,
      headers: {
        get: (h) => (h === "Content-Disposition"
          ? "attachment; filename*=UTF-8''%D1%82%D0%B5%D1%81%D1%82_%D0%B2%D1%8B%D0%B3%D1%80%D1%83%D0%B7%D0%BA%D0%B0.xlsx"
          : h === "X-Row-Count" ? "2" : null),
      },
      blob: async () => new window.Blob(["xlsx"]),
      json: async () => ({}),
    };
  } else if (url === "/api/profiles") data = { profiles: [] };
  else if (url === "/api/info") data = { version: "test" };
  else throw new Error("unexpected url: " + url);
  return {
    ok: true, status: 200,
    headers: { get: () => null },
    json: async () => data,
  };
};

const dom = new JSDOM(html, {
  runScripts: "outside-only",
  url: "http://127.0.0.1:8765/",
  pretendToBeVisual: true,
});
const { window } = dom;
const doc = window.document;
const errors = [];
window.addEventListener("error", (e) => errors.push("window.onerror: " + e.message));
window.console.error = (...a) => errors.push("console.error: " + a.join(" "));
window.fetch = fetchMock;
window.alert = () => {};
window.confirm = () => true;
window.prompt = () => "профиль";
window.URL.createObjectURL = () => "blob:mock";
window.URL.revokeObjectURL = () => {};
window.HTMLAnchorElement.prototype.click = function () {};

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const results = [];
function check(name, cond, extra) {
  results.push({ name, ok: !!cond, extra });
}

(async () => {
  try {
    window.eval(appJs);
  } catch (e) {
    errors.push("eval: " + (e && e.stack ? e.stack : e));
  }
  await wait(200);

  // 1. Инициализация
  check("нет ошибок выполнения", errors.length === 0, errors.join("\n"));
  const mapRows = doc.querySelectorAll("#mapBody tr");
  check("26 строк сопоставления", mapRows.length === 26, "получено " + mapRows.length);
  check("версия отображена", doc.getElementById("appVersion").textContent.includes("test"),
    doc.getElementById("appVersion").textContent);
  const parseError = doc.getElementById("parseError");
  check("нет сообщения об ошибке", parseError.classList.contains("hidden"), parseError.textContent);
  check("чипы правил отрисованы", doc.querySelectorAll("#mapBody .chip").length === 26,
    "чипов: " + doc.querySelectorAll("#mapBody .chip").length);
  check("кнопки предпросмотра заблокированы без файла",
    doc.getElementById("previewBtn").disabled && doc.getElementById("convertBtn").disabled);
  check("запрос defaults", fetchLog.includes("/api/defaults"), fetchLog.join(","));

  // 2. Загрузка файла (имитация выбора в input)
  const fileInput = doc.getElementById("fileInput");
  const file = new window.File([new Uint8Array([80, 75, 3, 4])], "тест.xlsx");
  Object.defineProperty(fileInput, "files", { value: [file], configurable: true });
  fileInput.dispatchEvent(new window.Event("change", { bubbles: true }));
  await wait(300);

  check("запрос parse после загрузки", fetchLog.includes("/api/parse"), fetchLog.join(","));
  check("имя файла показано", doc.getElementById("fileName").textContent.includes("тест.xlsx"),
    doc.getElementById("fileName").textContent);
  check("кнопки разблокированы",
    !doc.getElementById("previewBtn").disabled && !doc.getElementById("convertBtn").disabled);
  check("таблица сырых строк отрисована", doc.querySelectorAll("#rawTable tbody tr").length >= 2,
    "строк: " + doc.querySelectorAll("#rawTable tbody tr").length);
  const badges = doc.querySelectorAll("#mapBody .badge.ok");
  check("бейджи найденных источников", badges.length === 26, "ok-бейджей: " + badges.length);
  check("статус источника", doc.getElementById("sourceStats").textContent.includes("26"),
    doc.getElementById("sourceStats").textContent);

  // 3. Добавление правила
  const firstInput = doc.querySelector("#mapBody tr .rule-input");
  firstInput.value = "категория товаров";
  const enter = new window.KeyboardEvent("keydown", { key: "Enter", bubbles: true });
  firstInput.dispatchEvent(enter);
  await wait(50);
  const chipCount = doc.querySelectorAll("#mapBody .chip").length;
  check("правило добавлено", chipCount === 27, "чипов: " + chipCount);
  await wait(600); // дебаунс репарса

  // 4. Предпросмотр
  doc.getElementById("previewBtn").click();
  await wait(200);
  check("запрос preview", fetchLog.includes("/api/preview"), fetchLog.join(","));
  check("таблица предпросмотра", doc.querySelectorAll("#previewTable tbody tr").length === 2,
    "строк: " + doc.querySelectorAll("#previewTable tbody tr").length);
  check("заголовки предпросмотра", doc.querySelectorAll("#previewTable thead th").length === 26,
    "столбцов: " + doc.querySelectorAll("#previewTable thead th").length);
  check("предупреждения показаны",
    doc.querySelectorAll("#warnings li").length >= 1,
    "li: " + doc.querySelectorAll("#warnings li").length);
  check("счётчик строк", doc.getElementById("resultInfo").textContent.includes("2"),
    doc.getElementById("resultInfo").textContent);

  // 5. Конвертация
  doc.getElementById("convertBtn").click();
  await wait(200);
  check("запрос convert", fetchLog.includes("/api/convert"), fetchLog.join(","));
  check("результат конвертации", doc.getElementById("resultInfo").textContent.includes("Готово"),
    doc.getElementById("resultInfo").textContent);

  // 6. Итог: ошибок быть не должно
  check("по итогу нет ошибок", errors.length === 0, errors.join("\n"));

  let failed = 0;
  for (const r of results) {
    console.log((r.ok ? "OK   " : "FAIL ") + r.name + (r.ok || !r.extra ? "" : "\n      → " + r.extra));
    if (!r.ok) failed++;
  }
  console.log(failed === 0 ? "\nUI SMOKE: ALL PASS" : "\nUI SMOKE: " + failed + " FAILED");
  process.exit(failed === 0 ? 0 : 1);
})().catch((e) => {
  console.error("TEST CRASH:", e);
  process.exit(1);
});
