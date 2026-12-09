"use strict";

/* Конвертер выгрузки — фронтенд веб-интерфейса.
 * Состояние: выбранный файл + профиль сопоставления (mapping).
 * Все запросы идут на локальный сервер (см. internal/server). */

const $ = (sel) => document.querySelector(sel);

const state = {
  file: null,        // File, выбранный пользователем
  mapping: null,     // профиль сопоставления (JSON)
  columns: [],       // описание столбцов формата (id/key/description/asText)
  parse: null,       // последний ответ /api/parse
  reparseTimer: null,
};

/* ---------- утилиты ---------- */

async function api(path, options) {
  const res = await fetch(path, options);
  if (!res.ok) {
    let msg = "Ошибка HTTP " + res.status;
    try {
      const data = await res.json();
      if (data && data.error) msg = data.error;
    } catch (e) { /* не JSON — просто статус */ }
    throw new Error(msg);
  }
  return res;
}

function colDef(id) {
  return state.columns.find((c) => c.id === id);
}

function showParseError(msg) {
  const el = $("#parseError");
  if (!msg) {
    el.classList.add("hidden");
    el.textContent = "";
    return;
  }
  el.textContent = msg;
  el.classList.remove("hidden");
}

function fmtSize(n) {
  if (n < 1024) return n + " Б";
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + " КБ";
  return (n / (1024 * 1024)).toFixed(1) + " МБ";
}

/* Номер столбца Excel: 1 → A, 27 → AA */
function colName(n) {
  let s = "";
  while (n > 0) {
    const m = (n - 1) % 26;
    s = String.fromCharCode(65 + m) + s;
    n = Math.floor((n - 1) / 26);
  }
  return s;
}

function updateButtons() {
  const ready = !!state.file && !!state.parse;
  $("#previewBtn").disabled = !ready;
  $("#convertBtn").disabled = !ready;
}

function renderWarnings(list) {
  const ul = $("#warnings");
  ul.innerHTML = "";
  if (!list || list.length === 0) {
    const li = document.createElement("li");
    li.className = "ok";
    li.textContent = "Предупреждений нет.";
    ul.appendChild(li);
    return;
  }
  list.forEach((w) => {
    const li = document.createElement("li");
    li.textContent = w;
    ul.appendChild(li);
  });
}

/* ---------- файл ---------- */

function setFile(file) {
  state.file = file;
  state.parse = null;
  $("#fileName").textContent = file.name + " (" + fmtSize(file.size) + ")";
  $("#fileInfo").classList.remove("hidden");
  showParseError("");
  $("#previewWrap").classList.add("hidden");
  $("#resultInfo").textContent = "";
  updateButtons();
  reparse();
}

function clearFile() {
  state.file = null;
  state.parse = null;
  $("#fileInput").value = "";
  $("#fileInfo").classList.add("hidden");
  $("#sourceControls").classList.add("hidden");
  $("#rawWrap").classList.add("hidden");
  $("#previewWrap").classList.add("hidden");
  $("#warnings").innerHTML = "";
  $("#resultInfo").textContent = "";
  showParseError("");
  updateButtons();
  renderColumns();
}

/* ---------- сопоставление: пересчёт на сервере ---------- */

async function reparse() {
  if (!state.file) return;
  try {
    const fd = new FormData();
    fd.append("file", state.file);
    fd.append("mapping", JSON.stringify(state.mapping));
    const res = await api("/api/parse", { method: "POST", body: fd });
    state.parse = await res.json();
    showParseError("");
    renderSource();
    renderColumns();
    renderWarnings(state.parse.warnings || []);
  } catch (e) {
    state.parse = null;
    showParseError(e.message);
    renderColumns();
  }
  updateButtons();
}

function scheduleReparse() {
  if (!state.file) {
    renderColumns();
    return;
  }
  clearTimeout(state.reparseTimer);
  state.reparseTimer = setTimeout(reparse, 400);
}

/* ---------- блок 1: сведения об источнике ---------- */

function renderSource() {
  const p = state.parse;
  if (!p) return;
  $("#sourceControls").classList.remove("hidden");
  $("#rawWrap").classList.remove("hidden");

  const sheetSel = $("#sheetSelect");
  sheetSel.innerHTML = "";
  p.sheets.forEach((name) => {
    const o = document.createElement("option");
    o.value = name;
    o.textContent = name;
    sheetSel.appendChild(o);
  });
  sheetSel.value = p.sheet;

  const hrSel = $("#headerRowSelect");
  const curHr = state.mapping.options.headerRow || 1;
  hrSel.innerHTML = "";
  const maxRow = Math.max(p.firstRows.length, curHr);
  for (let i = 1; i <= maxRow; i++) {
    const o = document.createElement("option");
    o.value = String(i);
    o.textContent = String(i);
    hrSel.appendChild(o);
  }
  hrSel.value = String(curHr);

  $("#sourceStats").textContent =
    "столбцов в шапке: " + p.width +
    " · строк данных: " + p.rowCount +
    " · лист: " + p.sheet;

  const tbl = $("#rawTable");
  tbl.innerHTML = "";
  let w = p.width;
  p.firstRows.forEach((r) => { if (r.length > w) w = r.length; });

  const thead = document.createElement("thead");
  const hr = document.createElement("tr");
  const th0 = document.createElement("th");
  th0.textContent = "№";
  hr.appendChild(th0);
  for (let c = 0; c < w; c++) {
    const th = document.createElement("th");
    th.textContent = colName(c + 1);
    hr.appendChild(th);
  }
  thead.appendChild(hr);
  tbl.appendChild(thead);

  const tbody = document.createElement("tbody");
  p.firstRows.forEach((row, ri) => {
    const tr = document.createElement("tr");
    if (ri + 1 === curHr) tr.classList.add("row-active");
    const tdN = document.createElement("td");
    tdN.className = "rownum";
    tdN.textContent = String(ri + 1);
    tdN.title = "сделать этой строкой строку заголовков";
    tdN.addEventListener("click", () => {
      state.mapping.options.headerRow = ri + 1;
      reparse();
    });
    tr.appendChild(tdN);
    for (let c = 0; c < w; c++) {
      const td = document.createElement("td");
      td.textContent = row[c] !== undefined ? row[c] : "";
      tr.appendChild(td);
    }
    tbody.appendChild(tr);
  });
  tbl.appendChild(tbody);
}

/* ---------- блок 2: таблица сопоставления ---------- */

function renderColumns() {
  const tbody = $("#mapBody");
  tbody.innerHTML = "";
  if (!state.mapping) return;
  const cols = state.mapping.columns;
  const headers = state.parse ? state.parse.headers : [];
  const resolution = state.parse ? state.parse.resolution : [];

  cols.forEach((cm, idx) => {
    const def = colDef(cm.id) || { id: cm.id, key: "?", description: "", asText: false };
    const tr = document.createElement("tr");
    tr.dataset.idx = String(idx);

    const tdNum = document.createElement("td");
    tdNum.className = "c-num";
    tdNum.textContent = String(def.id);
    tr.appendChild(tdNum);

    const tdName = document.createElement("td");
    const k = document.createElement("div");
    k.className = "key";
    k.textContent = def.key;
    const d = document.createElement("div");
    d.className = "desc";
    d.textContent = def.description;
    tdName.append(k, d);
    tr.appendChild(tdName);

    /* источник: ручное закрепление или «по правилам» */
    const tdSrc = document.createElement("td");
    const sel = document.createElement("select");
    sel.className = "src-select";
    const o0 = document.createElement("option");
    o0.value = "0";
    o0.textContent = "по правилам";
    sel.appendChild(o0);
    headers.forEach((h, i) => {
      const o = document.createElement("option");
      o.value = String(i + 1);
      o.textContent = (i + 1) + ": " + (h || "(пусто)");
      sel.appendChild(o);
    });
    const pin = cm.sourceIndex || 0;
    if (pin > headers.length) {
      const o = document.createElement("option");
      o.value = String(pin);
      o.textContent = pin + ": (нет в файле)";
      sel.appendChild(o);
    }
    sel.value = String(pin);
    tdSrc.appendChild(sel);

    const badge = document.createElement("div");
    badge.className = "badge";
    const res = resolution.find((r) => r.id === cm.id);
    if (res && res.sourceIndex > 0) {
      const h = headers[res.sourceIndex - 1] || "";
      badge.classList.add("ok");
      badge.textContent = "✓ " + res.sourceIndex + ": " + (h || "(пусто)") + " — " + res.matchedBy;
    } else {
      badge.classList.add("warn");
      badge.textContent = cm.default
        ? "не найдено → значение по умолчанию"
        : "не найдено — будет пусто";
    }
    tdSrc.appendChild(badge);
    tr.appendChild(tdSrc);

    /* правила */
    const tdRules = document.createElement("td");
    const chips = document.createElement("div");
    chips.className = "chips";
    (cm.rules || []).forEach((rule, ri) => {
      const chip = document.createElement("span");
      chip.className = "chip" + (rule.type === "contains" ? " contains" : "");
      chip.textContent = rule.value + (rule.type === "contains" ? " ~" : "");
      const del = document.createElement("button");
      del.type = "button";
      del.className = "chip-del";
      del.dataset.rule = String(ri);
      del.textContent = "×";
      del.title = "Удалить правило";
      chip.appendChild(del);
      chips.appendChild(chip);
    });
    tdRules.appendChild(chips);

    const add = document.createElement("div");
    add.className = "add-rule";
    const inp = document.createElement("input");
    inp.className = "rule-input";
    inp.type = "text";
    inp.placeholder = "название…";
    const ruleType = document.createElement("select");
    ruleType.className = "rule-type";
    const eq = document.createElement("option");
    eq.value = "eq";
    eq.textContent = "равно";
    const cont = document.createElement("option");
    cont.value = "contains";
    cont.textContent = "содержит";
    ruleType.append(eq, cont);
    const addBtn = document.createElement("button");
    addBtn.type = "button";
    addBtn.className = "rule-add";
    addBtn.textContent = "+";
    addBtn.title = "Добавить правило";
    add.append(inp, ruleType, addBtn);
    tdRules.appendChild(add);
    tr.appendChild(tdRules);

    /* значение по умолчанию */
    const tdDef = document.createElement("td");
    const defInp = document.createElement("input");
    defInp.type = "text";
    defInp.className = "default-input";
    defInp.placeholder = "—";
    defInp.value = cm.default || "";
    defInp.addEventListener("change", () => {
      cm.default = defInp.value;
      scheduleReparse();
    });
    tdDef.appendChild(defInp);
    tr.appendChild(tdDef);

    /* тип значения */
    const tdType = document.createElement("td");
    const typeSel = document.createElement("select");
    typeSel.className = "type-select";
    const tAuto = document.createElement("option");
    tAuto.value = "auto";
    tAuto.textContent = "авто";
    const tText = document.createElement("option");
    tText.value = "text";
    tText.textContent = "текст";
    typeSel.append(tAuto, tText);
    const effText = cm.asText === true || (cm.asText == null && def.asText);
    typeSel.value = effText ? "text" : "auto";
    tdType.appendChild(typeSel);
    tr.appendChild(tdType);

    /* порядок */
    const tdOrder = document.createElement("td");
    tdOrder.className = "c-order";
    const up = document.createElement("button");
    up.type = "button";
    up.className = "move-up";
    up.textContent = "↑";
    up.title = "Переместить выше";
    up.disabled = idx === 0;
    const down = document.createElement("button");
    down.type = "button";
    down.className = "move-down";
    down.textContent = "↓";
    down.title = "Переместить ниже";
    down.disabled = idx === cols.length - 1;
    tdOrder.append(up, down);
    tr.appendChild(tdOrder);

    tbody.appendChild(tr);
  });
}

function addRuleFromRow(tr, cm) {
  const inp = tr.querySelector(".rule-input");
  const typeSel = tr.querySelector(".rule-type");
  const val = (inp.value || "").trim();
  if (!val) return;
  cm.rules.push({ type: typeSel.value === "contains" ? "contains" : "eq", value: val });
  renderColumns();
  const idx = state.mapping.columns.indexOf(cm);
  const newTr = document.querySelector('#mapBody tr[data-idx="' + idx + '"]');
  if (newTr) {
    const ni = newTr.querySelector(".rule-input");
    if (ni) ni.focus();
  }
  scheduleReparse();
}

/* ---------- предпросмотр / выгрузка ---------- */

async function doPreview() {
  if (!state.file) return;
  const btn = $("#previewBtn");
  btn.disabled = true;
  try {
    const fd = new FormData();
    fd.append("file", state.file);
    fd.append("mapping", JSON.stringify(state.mapping));
    const res = await api("/api/preview", { method: "POST", body: fd });
    const data = await res.json();
    renderPreview(data);
    renderWarnings(data.warnings || []);
    $("#resultInfo").textContent = "Строк к выгрузке: " + data.rowCount;
    if (data.skipped > 0) {
      $("#resultInfo").textContent += " (пропущено пустых: " + data.skipped + ")";
    }
  } catch (e) {
    showParseError(e.message);
  } finally {
    updateButtons();
  }
}

function renderPreview(data) {
  $("#previewWrap").classList.remove("hidden");
  const tbl = $("#previewTable");
  tbl.innerHTML = "";

  const thead = document.createElement("thead");
  const hr = document.createElement("tr");
  data.headers.forEach((h) => {
    const th = document.createElement("th");
    const a = document.createElement("div");
    a.className = "key";
    a.textContent = h;
    const b = document.createElement("div");
    b.className = "desc";
    const def = state.columns.find((c) => c.key === h);
    b.textContent = def ? def.description : "";
    th.append(a, b);
    hr.appendChild(th);
  });
  thead.appendChild(hr);
  tbl.appendChild(thead);

  const tbody = document.createElement("tbody");
  data.rows.forEach((row) => {
    const tr = document.createElement("tr");
    row.forEach((v) => {
      const td = document.createElement("td");
      td.textContent = v;
      tr.appendChild(td);
    });
    tbody.appendChild(tr);
  });
  tbl.appendChild(tbody);
}

async function doConvert() {
  if (!state.file) return;
  const btn = $("#convertBtn");
  btn.disabled = true;
  $("#resultInfo").textContent = "Конвертация…";
  try {
    const fd = new FormData();
    fd.append("file", state.file);
    fd.append("mapping", JSON.stringify(state.mapping));
    const res = await api("/api/convert", { method: "POST", body: fd });
    const blob = await res.blob();

    let name = "выгрузка.xlsx";
    const cd = res.headers.get("Content-Disposition") || "";
    const mStar = cd.match(/filename\*=UTF-8''([^;]+)/i);
    const mPlain = cd.match(/filename="?([^";]+)"?/i);
    if (mStar) name = decodeURIComponent(mStar[1]);
    else if (mPlain) name = mPlain[1];

    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = name;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 10000);

    const rows = res.headers.get("X-Row-Count") || "?";
    $("#resultInfo").textContent = "Готово: " + name + " · строк: " + rows;
  } catch (e) {
    $("#resultInfo").textContent = "";
    showParseError(e.message);
  } finally {
    updateButtons();
  }
}

/* ---------- профили ---------- */

async function refreshProfiles(selected) {
  const res = await api("/api/profiles");
  const data = await res.json();
  state.profiles = data.profiles || [];
  const sel = $("#profileSelect");
  const cur = selected !== undefined ? selected : sel.value;
  sel.innerHTML = "";
  const o0 = document.createElement("option");
  o0.value = "";
  o0.textContent = "— не выбран —";
  sel.appendChild(o0);
  state.profiles.forEach((n) => {
    const o = document.createElement("option");
    o.value = n;
    o.textContent = n;
    sel.appendChild(o);
  });
  sel.value = state.profiles.includes(cur) ? cur : "";
}

function applyMapping(m) {
  state.mapping = m;
  if (!state.mapping.options) state.mapping.options = {};
  syncOptions();
  renderColumns();
  scheduleReparse();
}

async function loadProfile(name) {
  if (!name) {
    alert("Выберите профиль в списке.");
    return;
  }
  const res = await api("/api/profiles/" + encodeURIComponent(name));
  const m = await res.json();
  applyMapping(m);
  localStorage.setItem("lastProfile", name);
  $("#profileSelect").value = name;
}

async function saveProfile() {
  const cur = $("#profileSelect").value;
  const name = (prompt("Имя профиля:", cur) || "").trim();
  if (!name) return;
  try {
    const res = await api("/api/profiles/" + encodeURIComponent(name), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(state.mapping),
    });
    const data = await res.json();
    state.mapping.name = data.name;
    await refreshProfiles(data.name);
    localStorage.setItem("lastProfile", data.name);
  } catch (e) {
    showParseError("Не удалось сохранить профиль: " + e.message);
  }
}

async function deleteProfile() {
  const name = $("#profileSelect").value;
  if (!name) {
    alert("Выберите профиль в списке.");
    return;
  }
  if (!confirm("Удалить профиль «" + name + "»?")) return;
  try {
    await api("/api/profiles/" + encodeURIComponent(name), { method: "DELETE" });
    await refreshProfiles("");
    localStorage.removeItem("lastProfile");
  } catch (e) {
    showParseError("Не удалось удалить профиль: " + e.message);
  }
}

async function resetMap() {
  try {
    const res = await api("/api/defaults");
    const data = await res.json();
    const opts = state.mapping ? state.mapping.options : data.mapping.options;
    data.mapping.options = opts; // настройки выгрузки (блок 3) не трогаем
    applyMapping(data.mapping);
  } catch (e) {
    showParseError(e.message);
  }
}

/* ---------- настройки (блок 3) ---------- */

function syncOptions() {
  const o = state.mapping.options;
  $("#optExplanations").checked = !!o.explanations;
  $("#optFraction").checked = !!o.fractionAsText;
  $("#optDecimals").value = o.decimals || "auto";
  $("#optStopEmpty").checked = !!o.stopAtEmptyRow;
}

/* ---------- привязка событий ---------- */

function bindUI() {
  $("#browseBtn").addEventListener("click", () => $("#fileInput").click());
  $("#fileInput").addEventListener("change", (e) => {
    if (e.target.files && e.target.files[0]) setFile(e.target.files[0]);
  });
  const dz = $("#dropzone");
  dz.addEventListener("dragover", (e) => {
    e.preventDefault();
    dz.classList.add("dragover");
  });
  dz.addEventListener("dragleave", () => dz.classList.remove("dragover"));
  dz.addEventListener("drop", (e) => {
    e.preventDefault();
    dz.classList.remove("dragover");
    if (e.dataTransfer.files && e.dataTransfer.files[0]) setFile(e.dataTransfer.files[0]);
  });
  $("#clearFile").addEventListener("click", clearFile);

  $("#sheetSelect").addEventListener("change", (e) => {
    state.mapping.options.sheet = e.target.value;
    reparse();
  });
  $("#headerRowSelect").addEventListener("change", (e) => {
    state.mapping.options.headerRow = parseInt(e.target.value, 10) || 1;
    reparse();
  });

  $("#optExplanations").addEventListener("change", (e) => {
    state.mapping.options.explanations = e.target.checked;
  });
  $("#optFraction").addEventListener("change", (e) => {
    state.mapping.options.fractionAsText = e.target.checked;
  });
  $("#optDecimals").addEventListener("change", (e) => {
    state.mapping.options.decimals = e.target.value;
  });
  $("#optStopEmpty").addEventListener("change", (e) => {
    state.mapping.options.stopAtEmptyRow = e.target.checked;
  });

  $("#resetMap").addEventListener("click", resetMap);
  $("#loadProfile").addEventListener("click", () => loadProfile($("#profileSelect").value));
  $("#saveProfile").addEventListener("click", saveProfile);
  $("#deleteProfile").addEventListener("click", deleteProfile);

  $("#previewBtn").addEventListener("click", doPreview);
  $("#convertBtn").addEventListener("click", doConvert);

  /* делегирование событий таблицы сопоставления */
  $("#mapBody").addEventListener("click", (e) => {
    const t = e.target;
    const tr = t.closest ? t.closest("tr") : null;
    if (!tr || tr.dataset.idx === undefined) return;
    const idx = parseInt(tr.dataset.idx, 10);
    const cols = state.mapping.columns;
    const cm = cols[idx];
    if (!cm) return;

    if (t.classList.contains("chip-del")) {
      const ri = parseInt(t.dataset.rule, 10);
      cm.rules.splice(ri, 1);
      renderColumns();
      scheduleReparse();
      return;
    }
    if (t.classList.contains("rule-add")) {
      addRuleFromRow(tr, cm);
      return;
    }
    if (t.classList.contains("move-up") && idx > 0) {
      cols.splice(idx - 1, 0, cols.splice(idx, 1)[0]);
      renderColumns();
      scheduleReparse();
      return;
    }
    if (t.classList.contains("move-down") && idx < cols.length - 1) {
      cols.splice(idx + 1, 0, cols.splice(idx, 1)[0]);
      renderColumns();
      scheduleReparse();
    }
  });

  $("#mapBody").addEventListener("keydown", (e) => {
    if (e.key !== "Enter") return;
    const t = e.target;
    if (!t.classList || !t.classList.contains("rule-input")) return;
    e.preventDefault();
    const tr = t.closest("tr");
    const idx = parseInt(tr.dataset.idx, 10);
    addRuleFromRow(tr, state.mapping.columns[idx]);
  });

  $("#mapBody").addEventListener("change", (e) => {
    const t = e.target;
    const tr = t.closest ? t.closest("tr") : null;
    if (!tr || tr.dataset.idx === undefined) return;
    const cm = state.mapping.columns[parseInt(tr.dataset.idx, 10)];
    if (!cm) return;
    if (t.classList.contains("src-select")) {
      cm.sourceIndex = parseInt(t.value, 10) || 0;
      renderColumns();
      scheduleReparse();
    } else if (t.classList.contains("type-select")) {
      cm.asText = t.value === "text" ? true : null;
      scheduleReparse();
    }
  });
}

/* ---------- старт ---------- */

async function init() {
  bindUI();
  const d = await (await api("/api/defaults")).json();
  state.columns = d.columns;
  state.mapping = d.mapping;
  syncOptions();
  renderColumns();
  await refreshProfiles();
  const last = localStorage.getItem("lastProfile");
  if (last && state.profiles.includes(last)) {
    try {
      await loadProfile(last);
    } catch (e) { /* профиль мог быть удалён — просто игнорируем */ }
  }
  try {
    const info = await (await api("/api/info")).json();
    $("#appVersion").textContent = "версия " + info.version;
  } catch (e) { /* версия не критична */ }
  updateButtons();
}

init().catch((e) => showParseError("Ошибка инициализации: " + e.message));
