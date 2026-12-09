(() => {
  'use strict';

  const state = {
    config: null,
    sourceToken: null,
    inspect: null,        // InspectResult
    mapping: {},          // target_key -> source index (int, -1 = none)
    lastFile: null,
    busy: false,
    aliasEditorTargetKey: null,
  };

  // ---------- Utilities ----------
  function $(id) { return document.getElementById(id); }

  function showToast(message, type = '') {
    const el = $('toast');
    el.textContent = message;
    el.className = 'toast ' + (type || '');
    el.classList.remove('hidden');
    clearTimeout(showToast._timer);
    showToast._timer = setTimeout(() => el.classList.add('hidden'), 3400);
  }

  function escapeHtml(s) {
    return String(s ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#039;');
  }

  async function api(url, opts = {}) {
    const res = await fetch(url, opts);
    const text = await res.text();
    let data = null;
    try { data = text ? JSON.parse(text) : null; } catch (e) {
      throw new Error('Некорректный ответ сервера: ' + text.slice(0, 200));
    }
    if (!res.ok) {
      const msg = (data && data.error) ? data.error : ('Ошибка HTTP ' + res.status);
      throw new Error(msg);
    }
    return data;
  }

  function setBusy(v) {
    state.busy = v;
    document.body.style.cursor = v ? 'progress' : '';
  }

  function normalizeForCompare(s) {
    return String(s || '')
      .trim()
      .toLowerCase()
      .replace(/ё/g, 'е')
      .replace(/\s+/g, ' ');
  }

  function getColumnsSorted() {
    const cols = (state.config && state.config.columns ? state.config.columns : []).slice();
    cols.sort((a, b) => (a.order - b.order) || String(a.key).localeCompare(String(b.key)));
    return cols;
  }

  function getTargetColumnsForTable() {
    // Only enabled columns, sorted by order, as requested.
    return getColumnsSorted().filter(c => c.enabled);
  }

  function isImageUrl(value) {
    const s = String(value || '').trim();
    if (!/^https?:\/\/\S+/i.test(s)) return false;
    if (/\.(jpg|jpeg|png|gif|webp|bmp|svg)(\?|#|$)/i.test(s)) return true;
    // common image CDNs/paths without extension
    if (/\/images?\//i.test(s)) return true;
    return false;
  }

  function isHttpUrl(value) {
    return /^https?:\/\/\S+/i.test(String(value || '').trim());
  }

  // ---------- Tabs ----------
  function initTabs() {
    const tabs = Array.from(document.querySelectorAll('.tab[data-tab]'));
    tabs.forEach(tab => {
      tab.addEventListener('click', () => {
        const name = tab.getAttribute('data-tab');
        switchTab(name);
      });
    });
  }

  function switchTab(name) {
    const tabs = Array.from(document.querySelectorAll('.tab[data-tab]'));
    tabs.forEach(t => t.classList.toggle('active', t.getAttribute('data-tab') === name));
    document.querySelectorAll('.tab-panel').forEach(p => {
      p.classList.toggle('active', p.id === 'tab-' + name);
    });
  }

  // ---------- Config ----------
  async function loadConfig() {
    const cfg = await api('/api/config');
    state.config = cfg;
    renderConfig();
    renderDataTable();
  }

  function renderConfig() {
    const cfg = state.config;
    if (!cfg) return;
    const tbody = $('settingsBody');
    const cols = getColumnsSorted();
    tbody.innerHTML = cols.map((col) => {
      return `
        <tr data-key="${escapeHtml(col.key)}">
          <td style="text-align:center;">
            <input class="cell-input cell-input-num" type="number" min="1" step="1" value="${escapeHtml(col.order)}" data-field="order">
          </td>
          <td>
            <input class="cell-input" type="text" value="${escapeHtml(col.name)}" data-field="name" placeholder="Название столбца">
          </td>
          <td>
            <div class="alias-cell">
              <button class="btn btn-secondary btn-small alias-edit-btn" data-action="edit-aliases">Синонимы…</button>
            </div>
          </td>
        </tr>
      `;
    }).join('');

    tbody.querySelectorAll('tr[data-key]').forEach(tr => {
      tr.querySelectorAll('[data-field]').forEach(input => {
        input.addEventListener('change', onColumnFieldChange);
      });
      const editBtn = tr.querySelector('[data-action="edit-aliases"]');
      if (editBtn) editBtn.addEventListener('click', () => openAliasEditor(tr.getAttribute('data-key')));
      const delBtn = tr.querySelector('[data-action="delete-col"]');
      if (delBtn) delBtn.addEventListener('click', onDeleteColumn);
    });

    const hr = document.getElementById('settingHeaderRow');
    const il = document.getElementById('settingIncludeLegend');
    const lg = document.getElementById('settingLegendGap');
    if (hr) hr.value = cfg.settings?.header_row || 1;
    if (il) il.checked = !!cfg.settings?.include_legend;
    if (lg) lg.value = cfg.settings?.legend_gap_rows ?? 3;
  }

  function findColumnIndexByKey(key) {
    if (!state.config) return -1;
    return state.config.columns.findIndex(c => c.key === key);
  }

  function onColumnFieldChange(e) {
    const input = e.target;
    const tr = input.closest('tr[data-key]');
    if (!tr) return;
    const key = tr.getAttribute('data-key');
    const idx = findColumnIndexByKey(key);
    if (idx < 0) return;
    const field = input.getAttribute('data-field');
    const col = state.config.columns[idx];

    if (field === 'order') {
      col.order = parseInt(input.value, 10) || 1;
    } else if (field === 'key') {
      const newKey = input.value.trim();
      if (!newKey) { showToast('Ключ не может быть пустым', 'error'); input.value = col.key; return; }
      const dup = state.config.columns.findIndex((c, i) => i !== idx && c.key.toLowerCase() === newKey.toLowerCase());
      if (dup >= 0) { showToast('Ключ уже используется: ' + newKey, 'error'); input.value = col.key; return; }
      if (state.mapping[col.key] !== undefined) {
        state.mapping[newKey] = state.mapping[col.key];
        delete state.mapping[col.key];
      }
      col.key = newKey;
      tr.setAttribute('data-key', newKey);
    } else if (field === 'name') {
      col.name = input.value.trim();
    } else if (field === 'enabled') {
      col.enabled = !!input.checked;
    }
    markConfigDirty();
    // keep preview header in sync
    renderDataTable();
  }

  function onDeleteColumn(e) {
    const tr = e.target.closest('tr[data-key]');
    if (!tr) return;
    const key = tr.getAttribute('data-key');
    if (!confirm('Удалить столбец "' + key + '" из настроек?')) return;
    state.config.columns = state.config.columns.filter(c => c.key !== key);
    delete state.mapping[key];
    renderConfig();
    renderDataTable();
    markConfigDirty();
  }

  function addColumn() {
    if (!state.config) return;
    const cols = state.config.columns;
    let maxOrder = 0;
    cols.forEach(c => { if (c.order > maxOrder) maxOrder = c.order; });
    let n = cols.length + 1;
    let key = 'new_column_' + n;
    while (cols.some(c => c.key === key)) { n++; key = 'new_column_' + n; }
    cols.push({
      order: maxOrder + 1,
      key: key,
      name: 'Новый столбец',
      aliases: [],
      enabled: true,
    });
    renderConfig();
    renderDataTable();
    markConfigDirty();
  }

  let _saveTimer = null;
  let _saveInFlight = false;
  let _saveQueued = false;

  function markConfigDirty() {
    scheduleAutoSave();
  }

  function scheduleAutoSave(delay = 700) {
    clearTimeout(_saveTimer);
    _saveTimer = setTimeout(() => { void saveConfig({ silent: true }); }, delay);
  }

  function collectConfigFromUI() {
    const cfg = JSON.parse(JSON.stringify(state.config));
    cfg.settings = cfg.settings || {};
    const hr = document.getElementById('settingHeaderRow');
    const il = document.getElementById('settingIncludeLegend');
    const lg = document.getElementById('settingLegendGap');
    if (hr) cfg.settings.header_row = parseInt(hr.value, 10) || 1;
    if (il) cfg.settings.include_legend = !!il.checked;
    if (lg) {
      const v = parseInt(lg.value, 10);
      cfg.settings.legend_gap_rows = (isNaN(v) || v < 0) ? 3 : v;
    }
    cfg.columns = state.config.columns;
    return cfg;
  }

  async function saveConfig(opts = {}) {
    const silent = !!opts.silent;
    if (_saveInFlight) { _saveQueued = true; return; }
    _saveInFlight = true;
    try {
      const cfg = collectConfigFromUI();
      const res = await api('/api/config', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(cfg),
      });
      state.config = res.config;
      // Do not re-render the whole settings form on every autosave (it would disrupt typing).
      // Just keep the data table header in sync.
      renderDataTable();
      const statusEl = document.getElementById('configSaveStatus');
      if (res.warning) {
        if (statusEl) { statusEl.textContent = 'Применено (не сохранено на диск)'; statusEl.style.color = '#b07a00'; }
        showToast(res.warning, 'error');
      } else {
        if (statusEl) { statusEl.textContent = 'Сохранено'; statusEl.style.color = '#2e8b5e'; }
        if (!silent) {
          if (res.alias_conflicts && Object.keys(res.alias_conflicts).length > 0) {
            const n = Object.keys(res.alias_conflicts).length;
            showToast('Настройки сохранены, но есть конфликты синонимов (' + n + '). Проверьте синонимы.', 'error');
          } else {
            showToast('Настройки сохранены', 'success');
          }
        } else if (res.alias_conflicts && Object.keys(res.alias_conflicts).length > 0) {
          const n = Object.keys(res.alias_conflicts).length;
          showToast('Есть конфликты синонимов (' + n + '). Проверьте синонимы.', 'error');
        }
      }
    } catch (err) {
      showToast('Не удалось сохранить настройки: ' + err.message, 'error');
    } finally {
      _saveInFlight = false;
      if (_saveQueued) {
        _saveQueued = false;
        scheduleAutoSave(200);
      }
    }
  }

  async function resetConfig() {
    if (!confirm('Сбросить настройки столбцов к шаблону по умолчанию? Текущие изменения будут потеряны.')) return;
    try {
      setBusy(true);
      const res = await api('/api/config/reset', { method: 'POST' });
      state.config = res.config;
      renderConfig();
      renderDataTable();
      const statusEl = document.getElementById('configSaveStatus');
      if (res.warning) {
        if (statusEl) { statusEl.textContent = 'Сброшено (не сохранено на диск)'; statusEl.style.color = '#b07a00'; }
        showToast(res.warning, 'error');
      } else {
        if (statusEl) { statusEl.textContent = 'Сброшено к шаблону'; statusEl.style.color = '#2e8b5e'; }
        showToast('Настройки сброшены к шаблону', 'success');
      }
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setBusy(false);
    }
  }

  // ---------- Aliases popover ----------
  function openAliasEditor(targetKey) {
    if (!state.config) return;
    const col = state.config.columns.find(c => c.key === targetKey);
    if (!col) return;
    state.aliasEditorTargetKey = targetKey;
    $('aliasPopoverSubtitle').textContent = 'Столбец: ' + (col.name || col.key);
    renderAliasList();
    $('aliasPopover').classList.remove('hidden');
    $('popoverBackdrop').classList.remove('hidden');
    setTimeout(() => $('aliasNewInput').focus(), 50);
  }

  function commitAliasInputs() {
    const col = getAliasEditorColumn();
    if (!col) return;
    const list = document.getElementById('aliasList');
    if (!list) return;
    list.querySelectorAll('[data-alias-input]').forEach(inp => {
      const idx = parseInt(inp.getAttribute('data-alias-input'), 10);
      if (isNaN(idx) || idx < 0 || idx >= col.aliases.length) return;
      col.aliases[idx] = inp.value;
    });
  }

  function closeAliasEditor() {
    // Commit any in-progress alias edits before closing.
    commitAliasInputs();
    state.aliasEditorTargetKey = null;
    $('aliasPopover').classList.add('hidden');
    $('popoverBackdrop').classList.add('hidden');
    $('aliasNewInput').value = '';
    // Flush any pending autosave so changes are persisted when the editor closes.
    scheduleAutoSave(0);
  }

  function getAliasEditorColumn() {
    if (!state.config || !state.aliasEditorTargetKey) return null;
    return state.config.columns.find(c => c.key === state.aliasEditorTargetKey) || null;
  }

  function renderAliasList() {
    const col = getAliasEditorColumn();
    const list = $('aliasList');
    if (!col) { list.innerHTML = '<div class="alias-empty">Столбец не найден</div>'; return; }
    const aliases = Array.isArray(col.aliases) ? col.aliases : [];
    if (aliases.length === 0) {
      list.innerHTML = '<div class="alias-empty">Синонимов пока нет. Добавьте название, которое может встретиться во входном файле.</div>';
      return;
    }
    list.innerHTML = aliases.map((a, i) => `
      <div class="alias-item" data-alias-index="${i}">
        <div class="alias-item-index">${i + 1}</div>
        <input class="alias-item-input" type="text" value="${escapeHtml(a)}" data-alias-input="${i}" placeholder="Синоним">
        <button class="alias-item-del" data-alias-del="${i}" title="Удалить">×</button>
      </div>
    `).join('');

    list.querySelectorAll('[data-alias-input]').forEach(inp => {
      inp.addEventListener('change', onAliasInputChange);
    });
    list.querySelectorAll('[data-alias-del]').forEach(btn => {
      btn.addEventListener('click', onAliasDelete);
    });
  }

  function onAliasInputChange(e) {
    const col = getAliasEditorColumn();
    if (!col) return;
    const idx = parseInt(e.target.getAttribute('data-alias-input'), 10);
    if (isNaN(idx) || idx < 0 || idx >= col.aliases.length) return;
    col.aliases[idx] = e.target.value; // keep as-is while editing; normalize on save
    markConfigDirty();
    renderConfig(); // refresh preview in table
    // keep popover open; do not rerender alias list to avoid losing focus
  }

  function onAliasDelete(e) {
    const col = getAliasEditorColumn();
    if (!col) return;
    const idx = parseInt(e.target.getAttribute('data-alias-del'), 10);
    if (isNaN(idx) || idx < 0 || idx >= col.aliases.length) return;
    col.aliases.splice(idx, 1);
    markConfigDirty();
    renderAliasList();
    renderConfig();
  }

  function addAliasFromInput() {
    const col = getAliasEditorColumn();
    if (!col) return;
    const inp = $('aliasNewInput');
    const val = inp.value.trim();
    if (!val) return;
    if (!Array.isArray(col.aliases)) col.aliases = [];
    const norm = normalizeForCompare(val);
    const exists = col.aliases.some(a => normalizeForCompare(a) === norm);
    if (exists) {
      showToast('Такой синоним уже есть', 'error');
      inp.focus();
      return;
    }
    col.aliases.push(val);
    inp.value = '';
    markConfigDirty();
    renderAliasList();
    renderConfig();
    inp.focus();
  }

  function initAliasPopover() {
    $('aliasPopoverClose').addEventListener('click', closeAliasEditor);
    $('popoverBackdrop').addEventListener('click', closeAliasEditor);
    $('aliasAddBtn').addEventListener('click', addAliasFromInput);
    $('aliasNewInput').addEventListener('keydown', (e) => {
      if (e.key === 'Enter') {
        e.preventDefault();
        addAliasFromInput();
      }
    });
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && ! $('aliasPopover').classList.contains('hidden')) {
        closeAliasEditor();
      }
    });
  }

  // ---------- Data table (main preview) ----------
  function renderDataTable() {
    const headNumbers = $('headNumbersRow');
    const headNames = $('headNamesRow');
    const tbody = $('dataBody');

    const targets = getTargetColumnsForTable();
    if (targets.length === 0) {
      headNumbers.innerHTML = '';
      headNames.innerHTML = '';
      tbody.innerHTML = '<tr class="empty-row"><td class="empty-cell"><div class="empty-state"><div class="empty-title">Нет настроенных столбцов</div><div class="empty-text">Добавьте столбцы во вкладке «Настройка столбцов».</div></div></td></tr>';
      return;
    }

    // Header row 1: numbers
    let hn = '<th class="row-num-head">№</th>';
    targets.forEach((col, i) => {
      hn += `<th style="width:${getColWidth(col.key)}px" data-col-key="${escapeHtml(col.key)}"><div class="th-inner">${i + 1}</div><span class="col-resizer" data-resize-col="${escapeHtml(col.key)}"></span></th>`;
    });
    headNumbers.innerHTML = hn;

    // Header row 2: names
    let hname = '<th class="row-num-head">Строка</th>';
    targets.forEach((col) => {
      const title = col.name || col.key;
      hname += `<th data-col-key="${escapeHtml(col.key)}" title="${escapeHtml(title)}"><div class="th-inner">${escapeHtml(title)}</div><span class="col-resizer" data-resize-col="${escapeHtml(col.key)}"></span></th>`;
    });
    headNames.innerHTML = hname;

    // Wire resizers
    wireColumnResizers($('dataTable'));

    // Body
    if (!state.inspect) {
      tbody.innerHTML = `<tr class="empty-row"><td colspan="${targets.length + 1}" class="empty-cell"><div class="empty-state"><div class="empty-title">Нет данных</div><div class="empty-text">Нажмите «Загрузить» и выберите .xlsx файл. Столбцы разложатся автоматически по правилам.</div></div></td></tr>`;
      updateStatusBar();
      return;
    }

    const rows = state.inspect.source.preview_rows || [];
    if (rows.length === 0) {
      tbody.innerHTML = `<tr class="empty-row"><td colspan="${targets.length + 1}" class="empty-cell"><div class="empty-state"><div class="empty-title">Файл загружен, но строк данных нет</div><div class="empty-text">Проверьте номер строки заголовков и выбранный лист.</div></div></td></tr>`;
      updateStatusBar();
      return;
    }

    tbody.innerHTML = rows.map((row, rowIdx) => {
      let tds = `<td class="row-num-cell">${rowIdx + 1}</td>`;
      targets.forEach((col) => {
        const srcIdx = state.mapping[col.key];
        let val = '';
        if (srcIdx !== undefined && srcIdx !== null && srcIdx >= 0 && srcIdx < row.length) {
          val = row[srcIdx] ?? '';
        }
        tds += `<td><div class="cell-content">${renderCellValue(val, col.key)}</div></td>`;
      });
      return `<tr>${tds}</tr>`;
    }).join('');

    // image click handlers
    tbody.querySelectorAll('[data-img-src]').forEach(el => {
      el.addEventListener('click', (e) => {
        e.preventDefault();
        openImageModal(el.getAttribute('data-img-src'));
      });
    });

    applyAllColumnWidths();
    syncHeaderStickyTops();
    updateStatusBar();
  }

  function renderCellValue(value, colKey) {
    const v = String(value ?? '');
    if (!v.trim()) return '';

    // Image column: show image preview immediately after file load
    if (colKey === 'media_img' && isImageUrl(v)) {
      const safe = escapeHtml(v);
      return `
        <div class="cell-img-wrap">
          <img class="cell-img-thumb" src="${safe}" alt="фото" loading="eager" data-img-src="${safe}" title="Нажмите, чтобы открыть" onerror="this.style.display='none'; this.nextElementSibling && (this.nextElementSibling.style.display='inline');">
          <a class="cell-img-link cell-img-link-fallback" href="${safe}" target="_blank" rel="noopener noreferrer" title="${safe}" style="display:none">открыть ссылку</a>
        </div>
      `;
    }

    // Other URL columns: clickable link (video included, but don't embed)
    if (isHttpUrl(v)) {
      const safe = escapeHtml(v);
      return `<a class="cell-link" href="${safe}" target="_blank" rel="noopener noreferrer" title="${safe}">${escapeHtml(shortenUrl(v))}</a>`;
    }

    return escapeHtml(v);
  }

  function shortenUrl(url) {
    const s = String(url);
    if (s.length <= 50) return s;
    return s.slice(0, 47) + '…';
  }



  function updateStatusBar() {
    const fileBadge = document.getElementById('fileBadge');
    const rowsBadge = document.getElementById('rowsBadge');
    const mapBadge = document.getElementById('mapBadge');
    const notice = document.getElementById('tableNotice');
    const statusBottom = document.getElementById('statusBottom');

    if (!state.inspect) {
      if (fileBadge) { fileBadge.textContent = 'Файл не загружен'; fileBadge.className = 'status-item muted'; }
      if (rowsBadge) rowsBadge.textContent = '';
      if (mapBadge) mapBadge.textContent = '';
      if (notice) { notice.classList.add('hidden'); notice.innerHTML = ''; }
      if (statusBottom) statusBottom.textContent = '';
      return;
    }

    const src = state.inspect.source;
    if (fileBadge) { fileBadge.innerHTML = '<strong>Файл:</strong> ' + escapeHtml(src.file_name); fileBadge.className = 'status-item'; }
    if (rowsBadge) { rowsBadge.innerHTML = '<strong>Строк:</strong> ' + escapeHtml(String(src.total_rows)); rowsBadge.className = 'status-item'; }

    const targets = getTargetColumnsForTable();
    let mapped = 0;
    targets.forEach(col => {
      const v = state.mapping[col.key];
      if (v !== undefined && v !== null && v >= 0) mapped++;
    });
    if (mapBadge) { mapBadge.innerHTML = '<strong>Сопоставлено столбцов:</strong> ' + mapped + ' / ' + targets.length; mapBadge.className = 'status-item'; }

    // warnings
    const warnings = buildWarnings();
    if (notice) {
      if (warnings.length > 0) {
        notice.classList.remove('hidden');
        notice.innerHTML = '<strong>Проверьте сопоставление:</strong><ul>' + warnings.map(w => '<li>' + escapeHtml(w) + '</li>').join('') + '</ul>';
      } else {
        notice.classList.add('hidden');
        notice.innerHTML = '';
      }
    }

    if (statusBottom) statusBottom.textContent = '';
  }

  function buildWarnings() {
    if (!state.inspect) return [];
    const result = state.inspect;
    const warnings = [];

    // conflicts from auto-mapping
    (result.conflicts || []).forEach(c => warnings.push(c));

    // duplicate assignments
    const usedBy = {};
    getTargetColumnsForTable().forEach(col => {
      const v = state.mapping[col.key];
      if (v === undefined || v === null || v < 0) return;
      if (!usedBy[v]) usedBy[v] = [];
      usedBy[v].push(col.name || col.key);
    });
    Object.keys(usedBy).forEach(k => {
      const names = usedBy[k];
      if (names.length > 1) {
        const sc = (result.source.columns || []).find(c => c.index === parseInt(k, 10));
        const colLabel = sc ? (sc.letter + ' "' + sc.header + '"') : ('индекс ' + k);
        warnings.push('Одна колонка источника ' + colLabel + ' назначена в несколько полей: ' + names.join(', ') + '.');
      }
    });

    // unmapped targets
    const unmappedTargets = getTargetColumnsForTable().filter(col => {
      const v = state.mapping[col.key];
      return v === undefined || v === null || v < 0;
    });
    if (unmappedTargets.length > 0) {
      const names = unmappedTargets.slice(0, 10).map(c => c.name || c.key);
      const more = unmappedTargets.length > 10 ? ' (и ещё ' + (unmappedTargets.length - 10) + ')' : '';
      warnings.push('Не сопоставлены: ' + names.join(', ') + more + '. Можно настроить правило/синоним или выбрать колонку в шапке таблицы.');
    }

    return warnings;
  }

  // ---------- Image modal ----------
  function openImageModal(src) {
    if (!src) return;
    closeImageModal();
    const modal = document.createElement('div');
    modal.className = 'img-modal';
    modal.id = 'imgModal';
    modal.innerHTML = `
      <button class="img-modal-close" id="imgModalClose" aria-label="Закрыть">×</button>
      <img src="${escapeHtml(src)}" alt="preview">
    `;
    modal.addEventListener('click', (e) => {
      if (e.target === modal) closeImageModal();
    });
    document.body.appendChild(modal);
    document.getElementById('imgModalClose').addEventListener('click', closeImageModal);
    document.addEventListener('keydown', onImageModalKey);
  }

  function closeImageModal() {
    const m = document.getElementById('imgModal');
    if (m) m.remove();
    document.removeEventListener('keydown', onImageModalKey);
  }

  function onImageModalKey(e) {
    if (e.key === 'Escape') closeImageModal();
  }

  // ---------- Column resizing ----------
  const columnWidths = {}; // key -> px

  function getColWidth(key) {
    if (columnWidths[key]) return columnWidths[key];
    // defaults
    const defaults = {
      parentid_name1: 180,
      name: 260,
      vendor_code: 120,
      brand: 140,
      price: 110,
      price_recommended: 130,
      price_wholesale: 110,
      warehouse_all: 120,
      delivery: 130,
      barcode: 140,
      country: 140,
      description_short: 220,
      description: 320,
      prop_warranty: 110,
      prop_quantity_min: 120,
      prop_length: 110,
      prop_width: 110,
      prop_height: 110,
      prop_weight_gross: 110,
      prop_unit: 90,
      prop_manufacturer: 220,
      prop_importer: 240,
      prop_promo_price: 110,
      prop_promo_date_finish: 140,
      media_img: 180,
      media_video: 180,
    };
    return defaults[key] || 140;
  }

  function wireColumnResizers(table) {
    if (!table) return;
    table.querySelectorAll('.col-resizer').forEach(handle => {
      handle.addEventListener('mousedown', onResizerMouseDown);
    });
  }

  function onResizerMouseDown(e) {
    e.preventDefault();
    e.stopPropagation();
    const handle = e.currentTarget;
    const key = handle.getAttribute('data-resize-col');
    if (!key) return;
    const th = handle.closest('th');
    if (!th) return;
    const startX = e.clientX;
    const startWidth = th.getBoundingClientRect().width;
    handle.classList.add('resizing');

    function onMove(ev) {
      const dx = ev.clientX - startX;
      const newW = Math.max(60, Math.round(startWidth + dx));
      columnWidths[key] = newW;
      applyColumnWidth(key, newW);
    }
    function onUp() {
      handle.classList.remove('resizing');
      document.removeEventListener('mousemove', onMove);
      document.removeEventListener('mouseup', onUp);
    }
    document.addEventListener('mousemove', onMove);
    document.addEventListener('mouseup', onUp);
  }

  function applyColumnWidth(key, widthPx) {
    const table = $('dataTable');
    if (!table) return;
    table.querySelectorAll(`th[data-col-key="${CSS.escape(key)}"]`).forEach(th => {
      th.style.width = widthPx + 'px';
      th.style.minWidth = widthPx + 'px';
      th.style.maxWidth = widthPx + 'px';
    });
  }

  function applyAllColumnWidths() {
    const table = $('dataTable');
    if (!table) return;
    getTargetColumnsForTable().forEach(col => {
      const w = getColWidth(col.key);
      table.querySelectorAll(`th[data-col-key="${CSS.escape(col.key)}"]`).forEach(th => {
        th.style.width = w + 'px';
        th.style.minWidth = w + 'px';
        th.style.maxWidth = w + 'px';
      });
    });
  }

  function syncHeaderStickyTops() {
    const table = document.getElementById('dataTable');
    if (!table) return;
    const firstRow = table.querySelector('thead tr.head-numbers');
    if (!firstRow) return;
    const h = firstRow.getBoundingClientRect().height;
    table.querySelectorAll('thead tr.head-names th').forEach(th => {
      th.style.top = h + 'px';
    });
  }

  // ---------- File upload / inspect / convert ----------
  function initUpload() {
    $('btnLoad').addEventListener('click', () => $('fileInput').click());
    $('fileInput').addEventListener('change', () => {
      const f = $('fileInput').files && $('fileInput').files[0];
      if (f) handleFile(f);
    });

    $('btnSave').addEventListener('click', doConvert);
    $('btnSettings').addEventListener('click', () => switchTab('settings'));
  }

  function getHeaderRow() {
    const el = $('headerRowInput');
    if (el) {
      const v = parseInt(el.value, 10);
      if (v > 0) return v;
    }
    if (state.config && state.config.settings && state.config.settings.header_row > 0) {
      return state.config.settings.header_row;
    }
    return 1;
  }

  function getSelectedSheet() {
    const el = $('sheetSelect');
    return el ? (el.value || '') : '';
  }

  async function handleFile(file, isReinspect = false) {
    const name = file.name || '';
    if (!name.toLowerCase().endsWith('.xlsx')) {
      showToast('Поддерживаются только файлы .xlsx', 'error');
      return;
    }
    state.lastFile = file;

    try {
      setBusy(true);
      $('fileBadge').innerHTML = '<strong>Файл:</strong> ' + escapeHtml(name) + ' <span class="muted">(загрузка...)</span>';

      const form = new FormData();
      form.append('file', file);
      const headerRow = getHeaderRow();
      form.append('header_row', String(headerRow));
      const sheet = getSelectedSheet();
      if (sheet && isReinspect) form.append('sheet_name', sheet);

      const res = await api('/api/inspect', { method: 'POST', body: form });
      state.sourceToken = res.source_token;
      state.inspect = res.result;
      applyInspectResult(res.result);
      switchTab('table');
      showToast('Файл загружен. Столбцы сопоставлены по правилам.', 'success');
    } catch (err) {
      showToast(err.message, 'error');
      $('fileBadge').innerHTML = '<strong>Ошибка:</strong> ' + escapeHtml(err.message);
    } finally {
      setBusy(false);
    }
  }

  function applyInspectResult(result) {
    const src = result.source;

    // Optional sheet selector (hidden in current UI, but keep logic safe)
    const sel = $('sheetSelect');
    if (sel) {
      sel.innerHTML = '';
      (src.sheets || []).forEach(name => {
        const opt = document.createElement('option');
        opt.value = name;
        opt.textContent = name;
        if (name === src.sheet_name) opt.selected = true;
        sel.appendChild(opt);
      });
      sel.disabled = (src.sheets || []).length <= 1;
    }
    const headerRowInput = $('headerRowInput');
    if (headerRowInput) headerRowInput.value = src.header_row || 1;
    const btnReinspect = $('btnReinspect');
    if (btnReinspect) btnReinspect.disabled = false;

    $('btnSave').disabled = false;
    const rememberBtn = document.getElementById('btnRememberRules'); if (rememberBtn) rememberBtn.disabled = false;

    // Mapping
    state.mapping = {};
    (result.mapping || []).forEach(m => {
      state.mapping[m.target_key] = (m.source_index !== undefined && m.source_index !== null) ? m.source_index : -1;
    });

    renderDataTable();
  }

  async function doConvert() {
    if (!state.sourceToken) {
      showToast('Сначала загрузите исходный файл', 'error');
      return;
    }
    try {
      setBusy(true);
      $('btnSave').disabled = true;

      const payload = {
        source_token: state.sourceToken,
        header_row: getHeaderRow(),
        sheet_name: getSelectedSheet(),
        mapping: state.mapping,
      };

      const res = await api('/api/convert', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });

      const downloadUrl = '/api/download/' + encodeURIComponent(res.download_id);
      const a = document.createElement('a');
      a.href = downloadUrl;
      a.download = res.file_name || 'result.xlsx';
      document.body.appendChild(a);
      a.click();
      a.remove();

      const r = res.result;
      showToast('Готово. Скачан файл: ' + (res.file_name || 'result.xlsx') + ' (строк: ' + r.rows_converted + ')', 'success');
      const statusBottom = document.getElementById('statusBottom');
      if (statusBottom) statusBottom.textContent = 'Файл сохранён: ' + (res.file_name || 'result.xlsx') + '. Строк: ' + r.rows_converted + ', столбцов: ' + r.columns_mapped + '/' + r.columns_total + '.';
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setBusy(false);
      $('btnSave').disabled = !state.sourceToken;
    }
  }

  // ---------- Remember mappings as rules ----------
  async function rememberCurrentMappingsAsRules() {
    if (!state.inspect || !state.config) {
      showToast('Сначала загрузите файл', 'error');
      return;
    }
    const sourceCols = state.inspect.source.columns || [];
    let added = 0;
    let targetsTouched = 0;

    (state.inspect.mapping || []).forEach(m => {
      const srcIndex = state.mapping[m.target_key];
      if (srcIndex === undefined || srcIndex === null || srcIndex < 0) return;
      const srcCol = sourceCols.find(c => c.index === srcIndex);
      if (!srcCol) return;
      const header = String(srcCol.header || '').trim();
      if (!header) return;

      const col = state.config.columns.find(c => c.key === m.target_key);
      if (!col) return;
      if (!Array.isArray(col.aliases)) col.aliases = [];

      const normHeader = normalizeForCompare(header);
      const existing = new Set();
      [col.key, col.name, ...(col.aliases || [])].forEach(v => existing.add(normalizeForCompare(v)));
      if (existing.has(normHeader)) return;

      col.aliases.push(header);
      added++;
      targetsTouched++;
    });



    if (added === 0) {
      showToast('Новых правил нет — текущие соответствия уже есть в синонимах.', 'success');
      return;
    }

    try {
      setBusy(true);
      const cfg = collectConfigFromUI();
      const res = await api('/api/config', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(cfg),
      });
      state.config = res.config;
      renderConfig();
      renderDataTable();
      if (res.warning) {
        $('configSaveStatus').textContent = 'Применено (не сохранено на диск)';
        $('configSaveStatus').style.color = '#b07a00';
        showToast(res.warning, 'error');
        return;
      }
      $('configSaveStatus').textContent = 'Сохранено';
      $('configSaveStatus').style.color = '#2e8b5e';
      showToast('Сохранено правил: ' + added + '. Теперь такие названия будут распознаваться автоматически.', 'success');
    } catch (err) {
      showToast('Не удалось сохранить правила: ' + err.message, 'error');
    } finally {
      setBusy(false);
    }
  }

  // ---------- Fullscreen ----------
  function toggleFullscreen() {
    const doc = document;
    const el = document.documentElement;
    const isFull = !!(doc.fullscreenElement || doc.webkitFullscreenElement);
    if (!isFull) {
      const req = el.requestFullscreen || el.webkitRequestFullscreen || el.msRequestFullscreen;
      if (req) {
        Promise.resolve(req.call(el)).catch(() => {
          showToast('Не удалось перейти в полноэкранный режим. Попробуйте F11.', 'warn');
        });
      } else {
        showToast('Полноэкранный режим не поддерживается в этом браузере. Попробуйте F11.', 'warn');
      }
    } else {
      const exit = doc.exitFullscreen || doc.webkitExitFullscreen || doc.msExitFullscreen;
      if (exit) Promise.resolve(exit.call(doc)).catch(() => {});
    }
  }

  // ---------- Shutdown ----------
  async function shutdown() {
    if (!confirm('Остановить программу?')) return;
    try {
      await api('/api/shutdown', { method: 'POST' });
    } catch (e) {
      // server may already be down
    }
    document.body.innerHTML = '<div style="padding:40px;font-family:sans-serif;color:#334"><h2>Приложение остановлено</h2><p>Можно закрыть окно (Alt+F4).</p></div>';
    try { window.close(); } catch (_) {}
    setTimeout(() => { try { window.close(); } catch (_) {} }, 300);
  }

  // ---------- Init ----------
  function initSettingsMenu() {
    document.querySelectorAll('.settings-menu-item[data-settings-section]').forEach(btn => {
      btn.addEventListener('click', () => {
        const name = btn.getAttribute('data-settings-section');
        document.querySelectorAll('.settings-menu-item[data-settings-section]').forEach(b => {
          b.classList.toggle('active', b === btn);
        });
        document.querySelectorAll('.settings-section').forEach(sec => {
          sec.classList.toggle('active', sec.id === 'settings-section-' + name);
        });
      });
    });
  }

  async function init() {
    initTabs();
    initUpload();
    initAliasPopover();
    initSettingsMenu();

    // Request fullscreen on first user interaction (browser blocks fullscreen without a gesture).
    const requestFullscreenOnce = () => {
      const el = document.documentElement;
      if (!document.fullscreenElement && !document.webkitFullscreenElement) {
        const req = el.requestFullscreen || el.webkitRequestFullscreen || el.msRequestFullscreen;
        if (req) Promise.resolve(req.call(el)).catch(() => {});
      }
      document.removeEventListener('click', requestFullscreenOnce, true);
      document.removeEventListener('keydown', requestFullscreenOnce, true);
    };
    document.addEventListener('click', requestFullscreenOnce, true);
    document.addEventListener('keydown', requestFullscreenOnce, true);

    const btnSaveConfig = document.getElementById('btnSaveConfig');
    if (btnSaveConfig) btnSaveConfig.addEventListener('click', () => saveConfig({ silent: false }));
    const btnResetConfig = document.getElementById('btnResetConfig');
    if (btnResetConfig) btnResetConfig.addEventListener('click', resetConfig);
    const btnAddColumn = document.getElementById('btnAddColumn');
    if (btnAddColumn) btnAddColumn.addEventListener('click', addColumn);
    const rememberBtn = document.getElementById('btnRememberRules');
    if (rememberBtn) rememberBtn.addEventListener('click', rememberCurrentMappingsAsRules);
    const fullscreenBtn = document.getElementById('btnFullscreen');
    if (fullscreenBtn) fullscreenBtn.addEventListener('click', toggleFullscreen);
    $('btnShutdown').addEventListener('click', shutdown);
    window.addEventListener('resize', () => { syncHeaderStickyTops(); });

    const settingHeaderRow = document.getElementById('settingHeaderRow');
    if (settingHeaderRow) settingHeaderRow.addEventListener('change', markConfigDirty);
    const settingIncludeLegend = document.getElementById('settingIncludeLegend');
    if (settingIncludeLegend) settingIncludeLegend.addEventListener('change', markConfigDirty);
    const settingLegendGap = document.getElementById('settingLegendGap');
    if (settingLegendGap) settingLegendGap.addEventListener('change', markConfigDirty);

    try {
      await loadConfig();
    } catch (err) {
      showToast('Не удалось загрузить конфиг: ' + err.message, 'error');
    }

    // default header row from config
    if (state.config && state.config.settings) {
      const headerRowInput = $('headerRowInput');
      if (headerRowInput) headerRowInput.value = state.config.settings.header_row || 1;
    }

    renderDataTable();
  }

  document.addEventListener('DOMContentLoaded', init);
})();
