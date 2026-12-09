(() => {
  'use strict';

  const state = {
    config: null,
    sourceToken: null,
    inspect: null,        // InspectResult
    mapping: {},          // target_key -> source index (int, -1 = none)
    lastFile: null,
    busy: false,
  };

  // ---------- Utilities ----------
  function $(id) { return document.getElementById(id); }

  function showToast(message, type = '') {
    const el = $('toast');
    el.textContent = message;
    el.className = 'toast ' + (type || '');
    el.classList.remove('hidden');
    clearTimeout(showToast._timer);
    showToast._timer = setTimeout(() => el.classList.add('hidden'), 3200);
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

  function downloadBlob(blob, filename) {
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  // ---------- Tabs ----------
  function initTabs() {
    const tabs = Array.from(document.querySelectorAll('.tab[data-tab]'));
    tabs.forEach(tab => {
      tab.addEventListener('click', () => {
        const name = tab.getAttribute('data-tab');
        tabs.forEach(t => t.classList.toggle('active', t === tab));
        document.querySelectorAll('.tab-panel').forEach(p => {
          p.classList.toggle('active', p.id === 'tab-' + name);
        });
      });
    });
  }

  // ---------- Config ----------
  async function loadConfig() {
    const cfg = await api('/api/config');
    state.config = cfg;
    renderConfig();
    renderHelpColumns();
    $('configStatus').textContent = 'Конфиг загружен';
    $('configStatus').className = 'pill pill-ok';
  }

  function getColumnsSorted() {
    const cols = (state.config && state.config.columns ? state.config.columns : []).slice();
    cols.sort((a, b) => (a.order - b.order) || String(a.key).localeCompare(String(b.key)));
    return cols;
  }

  function renderConfig() {
    const cfg = state.config;
    if (!cfg) return;
    const tbody = $('columnsBody');
    const cols = getColumnsSorted();
    tbody.innerHTML = cols.map((col, idx) => {
      const aliases = (col.aliases || []).join(', ');
      return `
        <tr class="${col.enabled ? '' : 'row-disabled'}" data-key="${escapeHtml(col.key)}">
          <td><input class="cell-input cell-input-order" type="number" min="1" step="1" value="${escapeHtml(col.order)}" data-field="order"></td>
          <td><input class="cell-input cell-input-key" type="text" value="${escapeHtml(col.key)}" data-field="key" placeholder="ключ"></td>
          <td><input class="cell-input cell-input-name" type="text" value="${escapeHtml(col.name)}" data-field="name" placeholder="Название"></td>
          <td class="aliases-cell"><input class="cell-input cell-input-aliases" type="text" value="${escapeHtml(aliases)}" data-field="aliases" placeholder="синоним1, синоним2, ..."></td>
          <td style="text-align:center"><input type="checkbox" ${col.enabled ? 'checked' : ''} data-field="enabled"></td>
          <td>
            <button class="btn btn-ghost btn-small btn-danger" data-action="delete" title="Удалить столбец">Удалить</button>
          </td>
        </tr>
      `;
    }).join('');

    // wire events
    tbody.querySelectorAll('tr[data-key]').forEach(tr => {
      tr.querySelectorAll('[data-field]').forEach(input => {
        input.addEventListener('change', onColumnFieldChange);
      });
      const del = tr.querySelector('[data-action="delete"]');
      if (del) del.addEventListener('click', onDeleteColumn);
    });

    // settings
    $('settingHeaderRow').value = cfg.settings?.header_row || 1;
    $('settingIncludeLegend').checked = !!cfg.settings?.include_legend;
    $('settingLegendGap').value = cfg.settings?.legend_gap_rows ?? 3;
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
      // check duplicate
      const dup = state.config.columns.findIndex((c, i) => i !== idx && c.key.toLowerCase() === newKey.toLowerCase());
      if (dup >= 0) { showToast('Ключ уже используется: ' + newKey, 'error'); input.value = col.key; return; }
      // update mapping state key if exists
      if (state.mapping[col.key] !== undefined) {
        state.mapping[newKey] = state.mapping[col.key];
        delete state.mapping[col.key];
      }
      col.key = newKey;
      tr.setAttribute('data-key', newKey);
    } else if (field === 'name') {
      col.name = input.value.trim();
    } else if (field === 'aliases') {
      col.aliases = input.value.split(',').map(s => s.trim()).filter(Boolean);
    } else if (field === 'enabled') {
      col.enabled = !!input.checked;
      tr.classList.toggle('row-disabled', !col.enabled);
    }
    markConfigDirty();
  }

  function onDeleteColumn(e) {
    const tr = e.target.closest('tr[data-key]');
    if (!tr) return;
    const key = tr.getAttribute('data-key');
    if (!confirm('Удалить столбец "' + key + '" из конфигурации?')) return;
    state.config.columns = state.config.columns.filter(c => c.key !== key);
    delete state.mapping[key];
    renderConfig();
    markConfigDirty();
  }

  function addColumn() {
    if (!state.config) return;
    const cols = state.config.columns;
    let maxOrder = 0;
    cols.forEach(c => { if (c.order > maxOrder) maxOrder = c.order; });
    // generate unique key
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
    markConfigDirty();
    // scroll to bottom
    const wrap = document.querySelector('#tab-settings .table-wrap');
    if (wrap) wrap.scrollTop = wrap.scrollHeight;
  }

  function markConfigDirty() {
    $('configSaveStatus').textContent = 'Есть несохранённые изменения';
    $('configSaveStatus').style.color = '#b07a00';
  }

  function collectConfigFromUI() {
    const cfg = JSON.parse(JSON.stringify(state.config));
    // read settings
    cfg.settings = cfg.settings || {};
    cfg.settings.header_row = parseInt($('settingHeaderRow').value, 10) || 1;
    cfg.settings.include_legend = !!$('settingIncludeLegend').checked;
    cfg.settings.legend_gap_rows = parseInt($('settingLegendGap').value, 10);
    if (isNaN(cfg.settings.legend_gap_rows) || cfg.settings.legend_gap_rows < 0) cfg.settings.legend_gap_rows = 3;
    // columns are already in state.config (live edited)
    cfg.columns = state.config.columns;
    return cfg;
  }

  async function saveConfig() {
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
      renderHelpColumns();
      if (res.warning) {
        $('configSaveStatus').textContent = 'Применено (не сохранено на диск)';
        $('configSaveStatus').style.color = '#b07a00';
        showToast(res.warning, 'error');
      } else {
        $('configSaveStatus').textContent = 'Сохранено';
        $('configSaveStatus').style.color = '#2e8b5e';
        if (res.alias_conflicts && Object.keys(res.alias_conflicts).length > 0) {
          const n = Object.keys(res.alias_conflicts).length;
          showToast('Настройки сохранены, но есть конфликты синонимов (' + n + '). Проверьте синонимы.', 'error');
        } else {
          showToast('Настройки сохранены', 'success');
        }
      }
      // If a file is loaded, re-run auto-mapping preview? No - keep user's mapping.
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setBusy(false);
    }
  }

  async function resetConfig() {
    if (!confirm('Сбросить настройки столбцов к шаблону по умолчанию? Текущие изменения будут потеряны.')) return;
    try {
      setBusy(true);
      const res = await api('/api/config/reset', { method: 'POST' });
      state.config = res.config;
      renderConfig();
      renderHelpColumns();
      if (res.warning) {
        $('configSaveStatus').textContent = 'Сброшено (не сохранено на диск)';
        $('configSaveStatus').style.color = '#b07a00';
        showToast(res.warning, 'error');
      } else {
        $('configSaveStatus').textContent = 'Сброшено к шаблону';
        $('configSaveStatus').style.color = '#2e8b5e';
        showToast('Настройки сброшены к шаблону', 'success');
      }
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setBusy(false);
    }
  }

  // ---------- File upload / inspect ----------
  function initUpload() {
    const area = $('uploadArea');
    const input = $('fileInput');

    area.addEventListener('click', () => input.click());
    input.addEventListener('change', () => {
      if (input.files && input.files[0]) handleFile(input.files[0]);
    });

    area.addEventListener('dragover', (e) => { e.preventDefault(); area.classList.add('dragover'); });
    area.addEventListener('dragleave', () => area.classList.remove('dragover'));
    area.addEventListener('drop', (e) => {
      e.preventDefault();
      area.classList.remove('dragover');
      const file = e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files[0];
      if (file) handleFile(file);
    });

    $('btnClearFile').addEventListener('click', clearFile);
    $('btnReinspect').addEventListener('click', () => {
      if (state.lastFile) handleFile(state.lastFile, true);
    });
    $('sheetSelect').addEventListener('change', () => {
      if (state.lastFile) handleFile(state.lastFile, true);
    });
  }

  async function handleFile(file, isReinspect = false) {
    const name = file.name || '';
    if (!name.toLowerCase().endsWith('.xlsx')) {
      showToast('Поддерживаются только файлы .xlsx', 'error');
      return;
    }
    state.lastFile = file;
    $('fileName').textContent = name;
    $('fileMeta').textContent = 'Размер: ' + formatBytes(file.size) + (isReinspect ? ' • перечитываем...' : ' • загружается...');
    $('fileInfo').classList.remove('hidden');

    try {
      setBusy(true);
      const form = new FormData();
      form.append('file', file);
      const headerRow = parseInt($('headerRowInput').value, 10) || 1;
      form.append('header_row', String(headerRow));
      const sheet = $('sheetSelect').value || '';
      if (sheet && isReinspect) form.append('sheet_name', sheet);

      const res = await api('/api/inspect', { method: 'POST', body: form });
      state.sourceToken = res.source_token;
      state.inspect = res.result;
      applyInspectResult(res.result);
      showToast('Файл загружен и разобран', 'success');
    } catch (err) {
      showToast(err.message, 'error');
      $('fileMeta').textContent = 'Ошибка: ' + err.message;
    } finally {
      setBusy(false);
    }
  }

  function clearFile() {
    state.lastFile = null;
    state.sourceToken = null;
    state.inspect = null;
    state.mapping = {};
    $('fileInput').value = '';
    $('fileInfo').classList.add('hidden');
    $('fileName').textContent = '';
    $('fileMeta').textContent = '';
    $('sheetSelect').innerHTML = '<option value="">— сначала загрузите файл —</option>';
    $('sheetSelect').disabled = true;
    $('btnReinspect').disabled = true;
    $('btnAutoMap').disabled = true;
    $('btnClearMapping').disabled = true;
    $('btnConvert').disabled = true;
    $('btnRememberRules').disabled = true;
    $('statRows').textContent = '—';
    $('statMapped').textContent = '—';
    $('statUnmapped').textContent = '—';
    $('convertWarnings').classList.add('hidden');
    $('convertWarnings').innerHTML = '';
    $('convertResult').classList.add('hidden');
    $('convertResult').innerHTML = '';
    renderMappingTable();
    renderPreview();
  }

  function formatBytes(bytes) {
    if (bytes < 1024) return bytes + ' Б';
    if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' КБ';
    return (bytes / (1024 * 1024)).toFixed(2) + ' МБ';
  }

  function applyInspectResult(result) {
    const src = result.source;
    // File meta
    $('fileMeta').textContent = 'Лист: ' + src.sheet_name + ' • Строк данных: ' + src.total_rows + ' • Столбцов в файле: ' + src.columns.length;

    // Sheet select
    const sel = $('sheetSelect');
    sel.innerHTML = '';
    (src.sheets || []).forEach(name => {
      const opt = document.createElement('option');
      opt.value = name;
      opt.textContent = name;
      if (name === src.sheet_name) opt.selected = true;
      sel.appendChild(opt);
    });
    sel.disabled = (src.sheets || []).length <= 1;

    $('headerRowInput').value = src.header_row || 1;
    $('btnReinspect').disabled = false;
    $('btnAutoMap').disabled = false;
    $('btnClearMapping').disabled = false;
    $('btnConvert').disabled = false;
    $('btnRememberRules').disabled = false;

    // Mapping
    state.mapping = {};
    (result.mapping || []).forEach(m => {
      state.mapping[m.target_key] = (m.source_index !== undefined && m.source_index !== null) ? m.source_index : -1;
    });

    renderMappingTable();
    renderPreview();
    updateStats();
    renderWarnings();
  }

  function updateStats() {
    const result = state.inspect;
    if (!result) {
      $('statRows').textContent = '—';
      $('statMapped').textContent = '—';
      $('statUnmapped').textContent = '—';
      return;
    }
    const total = result.source.total_rows || 0;
    const targets = (result.mapping || []).filter(m => m.enabled);
    let mapped = 0;
    targets.forEach(m => {
      const v = state.mapping[m.target_key];
      if (v !== undefined && v !== null && v >= 0) mapped++;
    });
    const srcCols = (result.source.columns || []).filter(c => (c.header || '').trim() !== '');
    const used = new Set();
    Object.keys(state.mapping).forEach(k => {
      const v = state.mapping[k];
      if (v >= 0) used.add(v);
    });
    let unmappedSrc = 0;
    srcCols.forEach(c => { if (!used.has(c.index)) unmappedSrc++; });

    $('statRows').textContent = String(total);
    $('statMapped').textContent = mapped + ' / ' + targets.length;
    $('statUnmapped').textContent = String(unmappedSrc);
  }

  function renderMappingTable() {
    const tbody = $('mappingBody');
    const result = state.inspect;
    if (!result) {
      tbody.innerHTML = '<tr class="empty-row"><td colspan="6">Загрузите исходный файл, чтобы увидеть сопоставление столбцов.</td></tr>';
      return;
    }

    const mappingList = (result.mapping || []).slice().sort((a, b) => a.target_order - b.target_order);
    const sourceCols = result.source.columns || [];

    // Build option HTML once
    const optionsHtml = ['<option value="-1">— не сопоставлять —</option>']
      .concat(sourceCols.map(sc => {
        const label = sc.letter + (sc.header ? ': ' + sc.header : ' (пустой заголовок)');
        return '<option value="' + sc.index + '">' + escapeHtml(label) + '</option>';
      }))
      .join('');

    tbody.innerHTML = mappingList.map(m => {
      const selected = (state.mapping[m.target_key] !== undefined) ? state.mapping[m.target_key] : -1;
      const isMapped = selected >= 0;
      const srcCol = isMapped ? sourceCols.find(c => c.index === selected) : null;
      const status = statusBadge(m, selected, srcCol);
      const rowClass = m.enabled ? '' : 'row-disabled';
      const selectClass = isMapped ? 'mapped' : (m.enabled ? 'unmapped' : '');
      return `
        <tr class="${rowClass}" data-target="${escapeHtml(m.target_key)}">
          <td class="col-order">${escapeHtml(m.target_order)}</td>
          <td class="col-target-key"><code>${escapeHtml(m.target_key)}</code></td>
          <td class="col-target-name">${escapeHtml(m.target_name)}${m.enabled ? '' : ' <span class="muted">(выкл.)</span>'}</td>
          <td class="col-arrow">←</td>
          <td class="col-source">
            <select class="map-select ${selectClass}" data-map-for="${escapeHtml(m.target_key)}">
              ${optionsHtml}
            </select>
          </td>
          <td class="col-status">${status}</td>
        </tr>
      `;
    }).join('');

    // Set selected values and wire events
    tbody.querySelectorAll('select[data-map-for]').forEach(sel => {
      const key = sel.getAttribute('data-map-for');
      const val = (state.mapping[key] !== undefined) ? String(state.mapping[key]) : '-1';
      sel.value = val;
      sel.addEventListener('change', onMappingChange);
    });
  }

  function statusBadge(m, selected, srcCol) {
    if (!m.enabled) return '<span class="badge badge-off">выключен</span>';
    if (selected < 0 || !srcCol) return '<span class="badge badge-warn">не сопоставлен</span>';
    // determine if this was auto or manual by comparing to inspect result
    const original = (state.inspect.mapping || []).find(x => x.target_key === m.target_key);
    const wasAuto = original && original.auto && original.source_index === selected;
    if (wasAuto) return '<span class="badge badge-ok">авто</span>';
    if (original && original.source_index === selected) return '<span class="badge badge-ok">совпадает</span>';
    return '<span class="badge badge-manual">вручную</span>';
  }

  function onMappingChange(e) {
    const sel = e.target;
    const key = sel.getAttribute('data-map-for');
    const val = parseInt(sel.value, 10);
    state.mapping[key] = isNaN(val) ? -1 : val;
    // re-render to update statuses/classes (simple and reliable)
    renderMappingTable();
    updateStats();
    renderWarnings();
  }

  function renderWarnings() {
    const result = state.inspect;
    const box = $('convertWarnings');
    if (!result) { box.classList.add('hidden'); box.innerHTML = ''; return; }

    const warnings = [];
    // Conflicts from server-side auto-mapping
    (result.conflicts || []).forEach(c => warnings.push(c));

    // Duplicate source assignments in current mapping
    const usedBy = {};
    const targets = (result.mapping || []);
    targets.forEach(m => {
      if (!m.enabled) return;
      const v = state.mapping[m.target_key];
      if (v === undefined || v === null || v < 0) return;
      if (!usedBy[v]) usedBy[v] = [];
      usedBy[v].push(m.target_key);
    });
    Object.keys(usedBy).forEach(k => {
      const keys = usedBy[k];
      if (keys.length > 1) {
        const sc = (result.source.columns || []).find(c => c.index === parseInt(k, 10));
        const colLabel = sc ? (sc.letter + ' "' + sc.header + '"') : ('индекс ' + k);
        warnings.push('Столбец источника ' + colLabel + ' назначен нескольким целевым столбцам: ' + keys.join(', ') + '.');
      }
    });

    // Unmapped enabled targets
    const unmappedTargets = targets.filter(m => m.enabled && (state.mapping[m.target_key] === undefined || state.mapping[m.target_key] < 0));
    if (unmappedTargets.length > 0) {
      const names = unmappedTargets.slice(0, 8).map(m => m.target_key);
      const more = unmappedTargets.length > 8 ? ' (и ещё ' + (unmappedTargets.length - 8) + ')' : '';
      warnings.push('Не сопоставлены целевые столбцы (' + unmappedTargets.length + '): ' + names.join(', ') + more + '. В результате они будут пустыми.');
    }

    // Unmapped source columns (with non-empty header)
    const used = new Set();
    Object.keys(state.mapping).forEach(k => { const v = state.mapping[k]; if (v >= 0) used.add(v); });
    const unmappedSrc = (result.source.columns || []).filter(c => (c.header || '').trim() !== '' && !used.has(c.index));
    if (unmappedSrc.length > 0) {
      const names = unmappedSrc.slice(0, 8).map(c => c.letter + ' "' + c.header + '"');
      const more = unmappedSrc.length > 8 ? ' (и ещё ' + (unmappedSrc.length - 8) + ')' : '';
      warnings.push('Столбцы источника без сопоставления (' + unmappedSrc.length + '): ' + names.join(', ') + more + '. Их данные не попадут в результат.');
    }

    if (warnings.length === 0) {
      box.classList.add('hidden');
      box.innerHTML = '';
      return;
    }
    box.classList.remove('hidden');
    box.innerHTML = '<div class="warnings-title">Проверьте перед конвертацией</div><ul>' +
      warnings.map(w => '<li>' + escapeHtml(w) + '</li>').join('') + '</ul>';
  }

  function renderPreview() {
    const result = state.inspect;
    const thead = $('previewHead');
    const tbody = $('previewRows');
    if (!result) {
      thead.innerHTML = '';
      tbody.innerHTML = '<tr class="empty-row"><td>Нет данных</td></tr>';
      return;
    }
    const cols = result.source.columns || [];
    const rows = result.source.preview_rows || [];

    thead.innerHTML = '<tr>' + cols.map(c => {
      const label = c.letter + (c.header ? ': ' + c.header : '');
      return '<th>' + escapeHtml(label) + '</th>';
    }).join('') + '</tr>';

    if (rows.length === 0) {
      tbody.innerHTML = '<tr class="empty-row"><td colspan="' + Math.max(cols.length, 1) + '">Нет строк данных</td></tr>';
      return;
    }
    tbody.innerHTML = rows.map(row => {
      return '<tr>' + cols.map((c, i) => {
        const v = (row && i < row.length) ? row[i] : '';
        return '<td title="' + escapeHtml(v) + '">' + escapeHtml(truncate(v, 120)) + '</td>';
      }).join('') + '</tr>';
    }).join('');
  }

  function truncate(s, n) {
    s = String(s ?? '');
    if (s.length <= n) return s;
    return s.slice(0, n - 1) + '…';
  }

  async function doConvert() {
    if (!state.sourceToken) {
      showToast('Сначала загрузите исходный файл', 'error');
      return;
    }
    try {
      setBusy(true);
      $('btnConvert').disabled = true;
      $('convertResult').classList.add('hidden');
      $('convertResult').className = 'result hidden';

      const payload = {
        source_token: state.sourceToken,
        header_row: parseInt($('headerRowInput').value, 10) || 1,
        sheet_name: $('sheetSelect').value || '',
        mapping: state.mapping,
      };

      const res = await api('/api/convert', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });

      // Trigger download
      const downloadUrl = '/api/download/' + encodeURIComponent(res.download_id);
      const a = document.createElement('a');
      a.href = downloadUrl;
      a.download = res.file_name || 'result.xlsx';
      document.body.appendChild(a);
      a.click();
      a.remove();

      const r = res.result;
      const msg = 'Готово. Строк: ' + r.rows_converted + ', столбцов сопоставлено: ' + r.columns_mapped + ' из ' + r.columns_total + '.';
      const el = $('convertResult');
      el.className = 'result';
      el.innerHTML = '<div class="result-title">Файл готов</div>' +
        '<div>' + escapeHtml(msg) + '</div>' +
        '<div style="margin-top:6px"><a href="' + escapeHtml(downloadUrl) + '" download="' + escapeHtml(res.file_name || 'result.xlsx') + '">Скачать ещё раз</a></div>';
      showToast('Конвертация завершена', 'success');
    } catch (err) {
      const el = $('convertResult');
      el.className = 'result error';
      el.innerHTML = '<div class="result-title">Ошибка</div><div>' + escapeHtml(err.message) + '</div>';
      showToast(err.message, 'error');
    } finally {
      setBusy(false);
      $('btnConvert').disabled = !state.sourceToken;
    }
  }

  function autoMapAgain() {
    if (state.lastFile) {
      handleFile(state.lastFile, true);
      return;
    }
    showToast('Сначала загрузите файл', 'error');
  }

  function clearMapping() {
    if (!state.inspect) return;
    (state.inspect.mapping || []).forEach(m => { state.mapping[m.target_key] = -1; });
    renderMappingTable();
    updateStats();
    renderWarnings();
  }

  function normalizeForCompare(s) {
    return String(s || '')
      .trim()
      .toLowerCase()
      .replace(/ё/g, 'е')
      .replace(/\s+/g, ' ');
  }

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
      showToast('Новых правил нет — все текущие соответствия уже сохранены в синонимах.', 'success');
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
      renderHelpColumns();
      if (res.warning) {
        $('configSaveStatus').textContent = 'Применено (не сохранено на диск)';
        $('configSaveStatus').style.color = '#b07a00';
        showToast(res.warning, 'error');
        return;
      }
      $('configSaveStatus').textContent = 'Сохранено';
      $('configSaveStatus').style.color = '#2e8b5e';
      showToast('Сохранено правил: ' + added + ' (для столбцов: ' + targetsTouched + '). Теперь такие названия будут распознаваться автоматически.', 'success');
    } catch (err) {
      showToast('Не удалось сохранить правила: ' + err.message, 'error');
    } finally {
      setBusy(false);
    }
  }

  // ---------- Help ----------
  function renderHelpColumns() {
    const tbody = $('helpColumnsBody');
    if (!tbody || !state.config) return;
    const cols = getColumnsSorted().filter(c => c.enabled);
    tbody.innerHTML = cols.map(c => `
      <tr>
        <td>${escapeHtml(c.order)}</td>
        <td><code>${escapeHtml(c.key)}</code></td>
        <td>${escapeHtml(c.name)}</td>
      </tr>
    `).join('');
  }

  // ---------- Shutdown ----------
  async function shutdown() {
    if (!confirm('Остановить программу?')) return;
    try {
      await api('/api/shutdown', { method: 'POST' });
      showToast('Приложение остановлено. Можно закрыть вкладку.', 'success');
      document.body.innerHTML = '<div style="padding:40px;font-family:sans-serif;color:#334"><h2>Приложение остановлено</h2><p>Можно закрыть эту вкладку.</p></div>';
    } catch (e) {
      // server may already be down
      document.body.innerHTML = '<div style="padding:40px;font-family:sans-serif;color:#334"><h2>Приложение остановлено</h2><p>Можно закрыть эту вкладку.</p></div>';
    }
  }

  // ---------- Preview toggle ----------
  function initPreviewToggle() {
    const btn = $('btnTogglePreview');
    const body = $('previewBody');
    btn.addEventListener('click', () => {
      const hidden = body.classList.toggle('hidden');
      btn.textContent = hidden ? 'Показать' : 'Свернуть';
    });
  }

  // ---------- Init ----------
  async function init() {
    initTabs();
    initUpload();
    initPreviewToggle();

    $('btnSaveConfig').addEventListener('click', saveConfig);
    $('btnResetConfig').addEventListener('click', resetConfig);
    $('btnAddColumn').addEventListener('click', addColumn);
    $('btnConvert').addEventListener('click', doConvert);
    $('btnAutoMap').addEventListener('click', autoMapAgain);
    $('btnClearMapping').addEventListener('click', clearMapping);
    $('btnRememberRules').addEventListener('click', rememberCurrentMappingsAsRules);
    $('btnShutdown').addEventListener('click', shutdown);

    // Mark config dirty on settings changes
    $('settingHeaderRow').addEventListener('change', markConfigDirty);
    $('settingIncludeLegend').addEventListener('change', markConfigDirty);
    $('settingLegendGap').addEventListener('change', markConfigDirty);

    try {
      await loadConfig();
    } catch (err) {
      showToast('Не удалось загрузить конфиг: ' + err.message, 'error');
      $('configStatus').textContent = 'Ошибка конфига';
      $('configStatus').className = 'pill pill-warn';
    }

    // default header row from config
    if (state.config && state.config.settings) {
      $('headerRowInput').value = state.config.settings.header_row || 1;
    }
  }

  document.addEventListener('DOMContentLoaded', init);
})();
