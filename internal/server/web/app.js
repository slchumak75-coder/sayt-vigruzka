(() => {
  'use strict';

  const state = {
    config: null,
    sourceToken: null,
    inspect: null,        // InspectResult
    mapping: {},          // target_key -> source index (int, -1 = none)
    compositeMapping: {}, // target_key -> ordered source indices for combined fields
    importSettingsSupplier: '',
    inspectSupplier: '',
    lastFile: null,
    lastOutputId: null,
    mailConfigured: false,
    mailPasswordConfigured: false,
    busy: false,
    categoryFilter: '',       // selected category filter for parentid_name1
    importerFilter: '',       // selected importer filter for prop_importer
    noveltyOnly: false,       // toggle to show only rows marked as new
    categorySelected: '',     // pending value selected in the column-filter popover
    categoryPopoverMode: 'filter',
    categoryPopoverFilterKey: 'parentid_name1',
    categoryEditingRow: null,
    categoryOverrides: {},    // original worksheet row number -> replacement category
    subcategoryOverrides: {}, // original worksheet row number -> replacement subcategory
    columnFilters: {},        // column key -> array of selected values (absent = no filter)
    columnSort: null,         // { key, dir: 'asc' | 'desc' } chosen in the column filter panel
    minimumQuantityOverrides: {}, // original worksheet row number -> minimum quantity
    categoryOptions: [],      // complete category list returned for the mapped source column
    categoryOptionsKey: '',
    categoryOptionsLoading: false,
    categoryRequest: 0,
    templateItems: [],
    templateByBarcode: new Map(),
    templateByArticle: new Map(),
    templateByName: new Map(),
    templateSupplier: '',
    templateDate: '',
    pendingTemplateFile: null,
    templateLoaded: false,
    templateLoadError: false,
    legacyTemplateAvailable: false,
    templateLoadPromise: null,
    templateEditMode: false,
    templatePreview: false,
    templateDirty: false,
    templateRevision: 0,
    templateSavePromise: null,
    templateSaveTimer: null,
    tableRows: [],
    tableColumns: [],
    renderedTableRange: null,
    tableScrollPending: false,
    tableLastScrollTop: 0,
    tableScrollDirection: 1,
  };

  // Render only the visible table window; keep every source row available to scroll through.
  const TABLE_ROW_HEIGHT = 150;
  const TABLE_OVERSCAN_ROWS = 8;
  const ROW_NUMBER_COLUMN_KEY = '__row_number__';
  const MINIMUM_QUANTITY_COLUMN_KEY = 'prop_quantity_min';
  const DIMENSION_COLUMN_KEYS = ['prop_length', 'prop_width', 'prop_height'];
  const MARKUP_COLUMN_KEY = 'markup';
  const SUPPLIER_LEAD_TIME_COLUMN_KEY = '__supplier_delivery_time__';
  const SUPPLIER_DELIVERY_COLUMN_KEY = '__supplier_delivery__';
  let tableImageObserver = null;
  // The app canvas is deliberately 125% of the viewport and scaled to 80%.
  // Keep DOM geometry used for popovers and resizing in that canvas coordinate space.
  const APP_UI_SCALE = 0.8;
  const TABLE_IMAGE_PRELOAD_SCREENS = 10;
  const TABLE_IMAGE_PRELOAD_CONCURRENCY = 4;
  let tableImagePreloadQueue = [];
  let tableImagePreloadActive = 0;
  const tableImagePreloadedURLs = new Set();
  const tableImagePreloadQueuedURLs = new Set();

  // ---------- Utilities ----------
  function $(id) { return document.getElementById(id); }

  function appViewport() {
    return {
      width: window.innerWidth / APP_UI_SCALE,
      height: window.innerHeight / APP_UI_SCALE,
    };
  }

  function appCoordinate(value) {
    return Number(value || 0) / APP_UI_SCALE;
  }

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

  function normalizeBarcode(value) {
    return String(value ?? '').trim();
  }

  function rebuildTemplateIndex() {
    const byBarcode = new Map();
    const byArticle = new Map();
    const byName = new Map();
    const ambiguous = { barcode: new Set(), article: new Set(), name: new Set() };
    const add = (index, ambiguousKeys, key, item) => {
      if (!key || ambiguousKeys.has(key)) return;
      const previous = index.get(key);
      if (previous && (previous.category !== item.category || previous.subcategory !== item.subcategory)) {
        index.delete(key);
        ambiguousKeys.add(key);
        return;
      }
      if (!previous) index.set(key, item);
    };
    state.templateItems.forEach((item) => {
      const normalized = {
        category: String(item.category ?? ''),
        subcategory: String(item.subcategory ?? ''),
        barcode: normalizeBarcode(item.barcode),
        article: String(item.article ?? '').trim(),
        name: String(item.name ?? '').trim(),
      };
      if (normalized.barcode) add(byBarcode, ambiguous.barcode, normalized.barcode.toLowerCase(), item);
      if (normalized.article) add(byArticle, ambiguous.article, normalizeForCompare(normalized.article), item);
      if (normalized.name) add(byName, ambiguous.name, normalizeForCompare(normalized.name), item);
    });
    state.templateByBarcode = byBarcode;
    state.templateByArticle = byArticle;
    state.templateByName = byName;
  }

  function setTemplateItems(items, dirty = false) {
    state.templateItems = (Array.isArray(items) ? items : [])
      .map(item => ({
        category: String(item.category ?? '').trim(),
        subcategory: String(item.subcategory ?? '').trim(),
        barcode: normalizeBarcode(item.barcode),
        article: String(item.article ?? '').trim(),
        name: String(item.name ?? '').trim(),
        values: String(item.values ?? '').trim(),
      }))
      .filter(item => item.barcode || item.article || item.name);
    rebuildTemplateIndex();
    state.templateDirty = dirty;
    state.templateRevision++;
    updateTemplateToolbar();
  }

  function getTemplateItemForRow(row) {
    const barcode = normalizeBarcode(getMappedRowValue(row, 'barcode'));
    if (barcode && state.templateByBarcode.has(barcode.toLowerCase())) return state.templateByBarcode.get(barcode.toLowerCase());
    const article = getMappedRowValue(row, 'vendor_code').trim();
    if (article && state.templateByArticle.has(normalizeForCompare(article))) return state.templateByArticle.get(normalizeForCompare(article));
    const name = getMappedRowValue(row, 'name').trim();
    if (name && state.templateByName.has(normalizeForCompare(name))) return state.templateByName.get(normalizeForCompare(name));
    return null;
  }

  function shouldFilterByTemplate() {
    return state.templatePreview && state.templateItems.length > 0;
  }

  function formatTemplateDate(value) {
    const date = String(value || '').trim();
    const match = date.match(/^(\d{4})-(\d{2})-(\d{2})$/);
    return match ? `${match[3]}.${match[2]}.${match[1]}` : date;
  }

  function updateTemplateToolbar() {
    if (state.templateItems.length === 0) state.templatePreview = false;
    const count = $('templateCount');
    const countLabel = 'В шаблоне: ' + state.templateItems.length + ' поз.';
    if (count) {
      count.textContent = countLabel;
      count.title = 'Количество позиций в шаблоне: ' + state.templateItems.length;
    }
    const identity = $('templateIdentityBadge');
    const templateStatus = state.templateLoadError
      ? 'ошибка загрузки'
      : (!state.templateLoaded
        ? 'загрузка…'
        : (state.templateItems.length > 0 ? (formatTemplateDate(state.templateDate) || 'без даты') : 'нет шаблона'));
    if (identity) {
      identity.textContent = state.templateSupplier
        ? `Шаблон: ${state.templateSupplier} · ${templateStatus}`
        : 'Шаблон: не выбран';
      identity.title = identity.textContent;
    }
    const transferButton = $('btnTransferTemplate');
    if (transferButton) {
      transferButton.disabled = !state.templateLoaded || state.templateItems.length === 0 || state.templateDirty;
      transferButton.title = state.templateDirty
        ? 'Сначала сохраните изменения шаблона'
        : 'Перенести текущий шаблон к другому поставщику';
    }
    const clearButton = $('btnClearTemplate');
    if (clearButton) {
      clearButton.disabled = !state.templateSupplier || !state.templateLoaded || state.templateItems.length === 0;
      clearButton.title = 'Удалить все позиции шаблона поставщика ' + (state.templateSupplier || '');
    }
    const importLegacyButton = $('btnImportLegacyTemplate');
    if (importLegacyButton) {
      importLegacyButton.disabled = !state.templateLoaded
        || !state.config?.selected_supplier
        || !state.legacyTemplateAvailable
        || state.templateItems.length > 0
        || state.templateDirty;
      importLegacyButton.title = state.legacyTemplateAvailable
        ? 'Назначить старый общий шаблон выбранному поставщику только по вашему подтверждению'
        : 'Старый общий шаблон не найден';
    }
    const menuButton = $('btnTemplateMenu');
    if (menuButton) {
      const dirtyHint = state.templateDirty ? ' (есть несохранённые изменения)' : '';
      menuButton.setAttribute('aria-label', 'Меню шаблона' + dirtyHint);
    }
    const label = $('currentTemplateLabel');
    if (label) {
      label.textContent = state.templateSupplier
        ? `Шаблон: ${state.templateSupplier} · ${templateStatus}`
        : 'Шаблон: не выбран';
    }
    const editButton = $('btnTemplateMode');
    if (editButton) {
      editButton.classList.toggle('is-active', state.templateEditMode);
      editButton.setAttribute('aria-pressed', String(state.templateEditMode));
    }
    const previewButton = $('btnTemplatePreview');
    if (previewButton) {
      previewButton.disabled = state.templateItems.length === 0;
      previewButton.classList.toggle('is-active', state.templatePreview);
      previewButton.setAttribute('aria-pressed', String(state.templatePreview));
    }
  }

  function renderSupplierPicker() {
    const suppliers = Array.isArray(state.config?.suppliers) ? state.config.suppliers : [];
    const picker = $('activeSupplierSelect');
    const selected = String(state.config?.selected_supplier || '').trim();
    const options = suppliers.map(name => `<option value="${escapeHtml(name)}">${escapeHtml(name)}</option>`).join('');
    if (picker) {
      picker.innerHTML = suppliers.length
        ? '<option value="">Выберите поставщика</option>' + options
        : '<option value="">Сначала добавьте поставщика</option>';
      picker.disabled = suppliers.length === 0;
      picker.value = suppliers.includes(selected) ? selected : '';
    }
    if (!state.templateSupplier && selected) state.templateSupplier = selected;
    const saveSupplier = $('templateSaveSupplier');
    if (saveSupplier) {
      const selectedSaveSupplier = state.pendingTemplateFile ? (saveSupplier.value || selected) : selected;
      saveSupplier.innerHTML = suppliers.length
        ? '<option value="">Выберите поставщика</option>' + options
        : '<option value="">Сначала добавьте поставщика</option>';
      saveSupplier.disabled = suppliers.length === 0 || !state.pendingTemplateFile;
      saveSupplier.value = suppliers.includes(selectedSaveSupplier) ? selectedSaveSupplier : '';
    }
    updateTemplateSaveDialogMode();
    updateTemplateToolbar();
  }

  function updateTemplateSaveDialogMode() {
    const importing = !!state.pendingTemplateFile;
    const title = $('templateSaveTitle');
    const description = $('templateSaveDescription');
    const confirm = $('btnConfirmTemplateSave');
    if (title) title.textContent = importing ? 'Импортировать шаблон' : 'Сохранение шаблона поставщика';
    if (description) description.textContent = importing
      ? 'Выберите поставщика для загруженного Excel-шаблона.'
      : 'Шаблон хранит категорию, подкатегорию, артикул, штрихкод и наименование.';
    if (confirm) confirm.textContent = importing ? 'Импортировать' : 'Сохранить';
  }

  async function loadTemplate(supplier = '', force = false) {
    const selectedSupplier = String(supplier || state.templateSupplier || state.config?.selected_supplier || '').trim();
    if (!selectedSupplier) {
      state.templateSupplier = '';
      state.templateDate = '';
      state.legacyTemplateAvailable = false;
      setTemplateItems([], false);
      state.templateLoaded = true;
      state.templateLoadError = false;
      renderSupplierPicker();
      return true;
    }
    if (state.templateDirty && state.templateSupplier && state.templateSupplier.toLowerCase() !== selectedSupplier.toLowerCase()) {
      showToast('Сохраните текущий шаблон перед переключением поставщика', 'warn');
      const selector = $('activeSupplierSelect');
      if (selector) selector.value = state.config?.selected_supplier || '';
      return false;
    }
    if (!force && state.templateLoaded && state.templateSupplier.toLowerCase() === selectedSupplier.toLowerCase()) return true;
    if (state.templateLoadPromise) {
      try { await state.templateLoadPromise; } catch (_) { /* retry for the currently selected supplier below */ }
    }
    if (!force && state.templateLoaded && state.templateSupplier.toLowerCase() === selectedSupplier.toLowerCase()) return true;
    state.templateLoadError = false;
    state.legacyTemplateAvailable = false;
    updateTemplateToolbar();
    const request = api('/api/templates?supplier=' + encodeURIComponent(selectedSupplier)).then((result) => {
      if (String(state.config?.selected_supplier || '').toLowerCase() !== selectedSupplier.toLowerCase()) return false;
      const template = result.template || {};
      state.legacyTemplateAvailable = !(template.items || []).length && !!result.legacy_template_available;
      if (String(state.config?.selected_supplier || '').toLowerCase() !== selectedSupplier.toLowerCase()) return false;
      state.templateSupplier = selectedSupplier;
      state.templateDate = String(template.date || '');
      setTemplateItems(template.items || [], false);
      state.templateLoaded = true;
      state.templateLoadError = false;
      state.categoryOverrides = {};
      state.subcategoryOverrides = {};
      state.columnFilters = {};
      renderSupplierPicker();
      renderDataTable();
      return true;
    }).catch((err) => {
      if (String(state.config?.selected_supplier || '').toLowerCase() === selectedSupplier.toLowerCase()) {
        state.templateLoadError = true;
        updateTemplateToolbar();
      }
      throw err;
    }).finally(() => {
      if (state.templateLoadPromise === request) state.templateLoadPromise = null;
    });
    state.templateLoadPromise = request;
    return request;
  }

  async function importLegacyTemplateForSelectedSupplier() {
    const supplier = String(state.config?.selected_supplier || '').trim();
    if (!supplier) {
      showToast('Сначала выберите поставщика', 'warn');
      return;
    }
    if (!state.legacyTemplateAvailable || state.templateItems.length > 0) {
      showToast('Старый общий шаблон сейчас недоступен для назначения', 'warn');
      return;
    }
    if (!window.confirm(`Старый шаблон не хранит имя поставщика. Назначить его поставщику «${supplier}»? Он не будет подключён к другим поставщикам.`)) return;
    try {
      setBusy(true);
      const result = await api('/api/templates/import-legacy', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ supplier }),
      });
      const template = result.template || {};
      state.templateSupplier = String(template.supplier || supplier);
      state.templateDate = String(template.date || '');
      state.legacyTemplateAvailable = false;
      setTemplateItems(template.items || [], false);
      state.templateLoaded = true;
      state.templateLoadError = false;
      state.categoryOverrides = {};
      state.subcategoryOverrides = {};
      state.columnFilters = {};
      renderSupplierPicker();
      renderDataTable();
      showToast(`Старый шаблон назначен поставщику «${supplier}»`, 'success');
    } catch (err) {
      showToast('Не удалось назначить старый шаблон: ' + err.message, 'error');
    } finally {
      setBusy(false);
    }
  }

  function scheduleTemplateSave(delay = 300) {
    if (!state.templateSupplier) {
      showToast('Сначала выберите поставщика для шаблона', 'warn');
      return;
    }
    clearTimeout(state.templateSaveTimer);
    state.templateSaveTimer = setTimeout(() => {
      state.templateSaveTimer = null;
      void saveTemplate(true);
    }, delay);
  }

  async function saveTemplate(silent = false, force = false) {
    if (state.templateSaveTimer) {
      clearTimeout(state.templateSaveTimer);
      state.templateSaveTimer = null;
    }
    if (state.templateSavePromise) {
      try {
        await state.templateSavePromise;
      } catch (err) {
        if (!silent) throw err;
        return false;
      }
      if (state.templateDirty || force) return saveTemplate(silent, force);
      return true;
    }
    if (!state.templateDirty && !force) return true;
    if (!state.templateSupplier) {
      if (!silent) showToast('Выберите поставщика для шаблона', 'warn');
      return false;
    }

    const revision = state.templateRevision;
    const payload = JSON.stringify({ supplier: state.templateSupplier, date: state.templateDate, items: state.templateItems });
    const request = api('/api/templates', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: payload,
    }).then((result) => {
      state.templateSupplier = result.template?.supplier || state.templateSupplier;
      state.templateDate = result.template?.date || state.templateDate;
      if (state.templateRevision === revision) state.templateDirty = false;
      updateTemplateToolbar();
    }).finally(() => {
      if (state.templateSavePromise === request) state.templateSavePromise = null;
    });
    state.templateSavePromise = request;
    try {
      await request;
    } catch (err) {
      if (!silent) throw err;
      return false;
    }
    if (state.templateDirty) return saveTemplate(silent);
    return true;
  }

  function setBusy(v) {
    state.busy = v;
    document.body.style.cursor = v ? 'progress' : '';
    const clearTableButton = document.getElementById('btnClearTable');
    if (clearTableButton) clearTableButton.disabled = state.busy || !state.inspect;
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

  function isExportEnabled(col) {
    if (col.export === undefined || col.export === null) return true;
    return !!col.export;
  }

  function getTargetColumnsForTable() {
    // Show all configured columns, then the active supplier's delivery values.
    const columns = getColumnsSorted();
    if (!state.config) return columns;
    return columns.concat([
      { key: SUPPLIER_LEAD_TIME_COLUMN_KEY, name: 'Срок поставки' },
      { key: SUPPLIER_DELIVERY_COLUMN_KEY, name: 'Доставка' },
    ]);
  }

  function isImageUrl(value) {
    const s = String(value || '').trim();
    if (/^data:image\/(png|jpe?g|gif|webp|bmp);base64,[A-Za-z0-9+/]+=*$/i.test(s)) return true;
    if (!/^https?:\/\/\S+/i.test(s)) return false;
    if (/\.(jpg|jpeg|png|gif|webp|bmp|svg)(\?|#|$)/i.test(s)) return true;

    // Google Drive download/view links omit the image extension. Recognize only
    // file-shaped Drive URLs with an ID; the thumbnail endpoint still validates
    // the destination and the downloaded bytes before serving them.
    try {
      const parsed = new URL(s);
      if (parsed.hostname.toLowerCase() === 'drive.google.com') {
        if ((parsed.pathname === '/uc' || parsed.pathname === '/open') && parsed.searchParams.has('id')) return true;
        if (/^\/file\/d\/[^/]+(?:\/|$)/.test(parsed.pathname)) return true;
      }
    } catch (_) {
      return false;
    }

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
    // Close floating popovers when switching tabs.
    if (typeof closeCategoryPopover === 'function') closeCategoryPopover();
    const tabs = Array.from(document.querySelectorAll('.tab[data-tab]'));
    tabs.forEach(t => t.classList.toggle('active', t.getAttribute('data-tab') === name));
    document.querySelectorAll('.tab-panel').forEach(p => {
      p.classList.toggle('active', p.id === 'tab-' + name);
    });
    if (name === 'table') {
      window.requestAnimationFrame(() => {
        renderVisibleTableRows(true);
        syncHeaderStickyTops();
      });
    }
  }

  // ---------- Config ----------
  async function loadConfig() {
    const cfg = await api('/api/config');
    // A supplier from a previous run is not an explicit selection in this session.
    // Require the user to choose one before showing its identity or loading its template.
    cfg.selected_supplier = '';
    state.config = cfg;
    state.categoryRows = null;
    state.openCategoryRow = null;
    state.supplierRows = null;
    state.importSettingsSupplier = '';
    state.templateSupplier = '';
    state.templateDate = '';
    restoreColumnWidths(cfg);
    renderConfig();
    renderDataTable();
  }

  function getSupplierImportProfile(name, create = false) {
    if (!state.config) return {};
    const profiles = state.config.supplier_import_profiles || (create ? (state.config.supplier_import_profiles = {}) : {});
    if (profiles[name]) return profiles[name];
    const existing = Object.keys(profiles).find((key) => key.trim().toLowerCase() === String(name || '').trim().toLowerCase());
    if (existing) return profiles[existing];
    if (!create) return {};
    return (profiles[name] = { columns: {} });
  }

  function getCurrentImportSourceColumns(name) {
    return state.inspect && String(state.inspectSupplier || '').trim().toLowerCase() === String(name || '').trim().toLowerCase()
      ? (state.inspect.source?.columns || []) : [];
  }

  function resolveSavedImportIndices(refs, columns) {
    const resolved = [];
    (Array.isArray(refs) ? refs : []).forEach((ref) => {
      let index = -1;
      if (String(ref?.header || '').trim()) {
        const exact = columns.find((column) => Number(column.index) === Number(ref.index)
          && normalizeForCompare(column.header) === normalizeForCompare(ref.header));
        const byHeader = exact || columns.find((column) => normalizeForCompare(column.header) === normalizeForCompare(ref.header));
        if (byHeader) index = Number(byHeader.index);
      } else if (Number.isInteger(Number(ref?.index)) && columns.some((column) => Number(column.index) === Number(ref.index))) {
        index = Number(ref.index);
      }
      if (index >= 0 && !resolved.includes(index)) resolved.push(index);
    });
    return resolved;
  }

  function onSupplierImportColumnChange(event) {
    const field = event.currentTarget;
    const headers = String(field.value || '').split('\n').map((value) => value.trim()).filter(Boolean);
    applyImportHeaders(String(field.dataset.importTarget || ''), headers);
  }

  // Stores the chosen supplier column names for one target field and refreshes the table.
  function applyImportHeaders(key, headers) {
    const supplierName = String(state.importSettingsSupplier || state.config?.selected_supplier || '').trim();
    if (!supplierName || !state.config) return;
    const sourceColumns = getCurrentImportSourceColumns(supplierName);
    const profile = getSupplierImportProfile(supplierName, true);
    profile.columns = profile.columns || {};
    if (sourceColumns.length) {
      profile.header_row = Number(state.inspect.source?.header_row) || 1;
      profile.sheet_name = String(state.inspect.source?.sheet_name || '');
    }
    const isComposite = key === 'description_short' || key === 'description';
    if (headers.length === 0) {
      // An empty value means "not set": the column is matched automatically by its name.
      delete profile.columns[key];
      state.mapping[key] = -1;
      if (isComposite) state.compositeMapping[key] = [];
    } else {
      const refs = headers.map((header) => {
        const match = sourceColumns.find((column) => normalizeForCompare(column.header) === normalizeForCompare(header));
        return { index: match ? Number(match.index) : -1, header };
      });
      profile.columns[key] = refs;
      const indices = refs.map((ref) => ref.index).filter((index) => index >= 0);
      state.mapping[key] = indices.length ? indices[0] : -1;
      if (isComposite) state.compositeMapping[key] = indices;
    }
    markConfigDirty();
    renderDataTable();
    renderConfig();
  }

  // Column names currently chosen for a target field (same rules as the table shows them).
  function currentImportHeaderValues(key) {
    const supplierName = String(state.importSettingsSupplier || state.config?.selected_supplier || '').trim();
    const sourceColumns = getCurrentImportSourceColumns(supplierName);
    const profile = getSupplierImportProfile(supplierName);
    const headerByIndex = (index) => String(sourceColumns.find((column) => Number(column.index) === Number(index))?.header || '').trim();
    let values;
    if (Object.prototype.hasOwnProperty.call(profile.columns || {}, key)) {
      values = (profile.columns[key] || []).map((ref) => String(ref?.header || '').trim() || headerByIndex(ref?.index));
    } else {
      const multi = key === 'description_short' || key === 'description';
      const indices = multi && Array.isArray(state.compositeMapping[key]) ? state.compositeMapping[key] : [Number(state.mapping[key])];
      values = indices.filter((index) => index >= 0).map(headerByIndex);
    }
    return values.filter(Boolean);
  }

  // ---------- «Настройка загрузки»: составные поля (краткая/полная характеристика) ----------
  // Кнопка + плавающая панель с флажками столбцов из загруженного файла поставщика.
  let importMultiPopupEl = null;

  function uniqueSourceHeaders(supplierName) {
    const seen = new Map();
    getCurrentImportSourceColumns(supplierName).forEach((column) => {
      const header = String(column.header || '').trim();
      const key = normalizeForCompare(header);
      if (header && !seen.has(key)) seen.set(key, header);
    });
    return [...seen.values()];
  }

  function closeImportMulti() {
    state.importMultiKey = null;
    if (importMultiPopupEl) importMultiPopupEl.remove();
    importMultiPopupEl = null;
  }

  function importMultiPopupHtml(key) {
    const supplierName = String(state.importSettingsSupplier || state.config?.selected_supplier || '').trim();
    const headers = uniqueSourceHeaders(supplierName);
    if (!headers.length) {
      return '<div class="template-current-label">Сначала загрузите пример файла поставщика (кнопка «Загрузить пример»).</div>';
    }
    const selected = new Set(currentImportHeaderValues(key).map((header) => normalizeForCompare(header)));
    return headers.map((header) => `
      <label class="import-multi-item"><input type="checkbox" data-import-check="${escapeHtml(header)}"${selected.has(normalizeForCompare(header)) ? ' checked' : ''}><span>${escapeHtml(header)}</span></label>`).join('');
  }

  // Places a fixed panel under its anchor (above it when there is no room below).
  function placeFloatingPanel(panel, anchor) {
    const rect = anchor.getBoundingClientRect();
    const width = Math.max(rect.width, 280);
    const height = panel.offsetHeight || 200;
    const spaceBelow = window.innerHeight - rect.bottom;
    const top = spaceBelow >= height + 8 || spaceBelow >= rect.top
      ? rect.bottom + 4
      : Math.max(8, rect.top - height - 4);
    panel.style.top = `${top}px`;
    panel.style.left = `${Math.min(rect.left, window.innerWidth - width - 8)}px`;
    panel.style.width = `${width}px`;
  }

  function renderImportMultiPopup() {
    const key = state.importMultiKey;
    const anchor = key ? document.querySelector(`#settingsBody [data-import-multi="${key}"]`) : null;
    if (!anchor) { closeImportMulti(); return; }
    if (!importMultiPopupEl) {
      importMultiPopupEl = document.createElement('div');
      importMultiPopupEl.className = 'template-menu cat-dd-popup import-multi-popup';
      importMultiPopupEl.setAttribute('role', 'group');
      document.body.appendChild(importMultiPopupEl);
    }
    importMultiPopupEl.innerHTML = importMultiPopupHtml(key);
    placeFloatingPanel(importMultiPopupEl, anchor);
  }

  function initImportMulti() {
    const tbody = $('settingsBody');
    if (!tbody) return;
    tbody.addEventListener('click', (event) => {
      const button = event.target.closest('[data-import-multi]');
      if (!button) return;
      const key = String(button.dataset.importMulti || '');
      if (state.importMultiKey === key) { closeImportMulti(); return; }
      state.importMultiKey = key;
      renderImportMultiPopup();
    });
    document.addEventListener('change', (event) => {
      if (!importMultiPopupEl || !event.target.matches?.('[data-import-check]')) return;
      const supplierName = String(state.importSettingsSupplier || state.config?.selected_supplier || '').trim();
      const checked = new Set([...importMultiPopupEl.querySelectorAll('[data-import-check]:checked')]
        .map((input) => normalizeForCompare(input.dataset.importCheck)));
      const headers = uniqueSourceHeaders(supplierName).filter((header) => checked.has(normalizeForCompare(header)));
      applyImportHeaders(state.importMultiKey, headers);
    });
    // Clicking outside the trigger and the panel closes it.
    document.addEventListener('mousedown', (event) => {
      if (!importMultiPopupEl) return;
      if (importMultiPopupEl.contains(event.target) || event.target.closest?.('[data-import-multi]')) return;
      closeImportMulti();
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && importMultiPopupEl) closeImportMulti();
    });
    window.addEventListener('scroll', () => {
      const anchor = state.importMultiKey ? document.querySelector(`#settingsBody [data-import-multi="${state.importMultiKey}"]`) : null;
      if (importMultiPopupEl && anchor) placeFloatingPanel(importMultiPopupEl, anchor);
    }, true);
    window.addEventListener('resize', () => closeImportMulti());
  }

  function renderConfig() {
    const cfg = state.config;
    if (!cfg) return;
    const tbody = $('settingsBody');
    const cols = getColumnsSorted();
    const supplierName = String(state.importSettingsSupplier || cfg.selected_supplier || '').trim();
    const sourceColumns = getCurrentImportSourceColumns(supplierName);
    const profile = getSupplierImportProfile(supplierName);
    const context = document.getElementById('settingsSupplierContext');
    if (context) {
      context.textContent = supplierName
        ? `Профиль загрузки: ${supplierName}. Настройки источника независимы от других поставщиков.`
        : 'Сначала добавьте и выберите поставщика в разделе «Настройка поставщиков».';
    }
    const sampleButton = document.getElementById('btnLoadImportSample');
    if (sampleButton) sampleButton.disabled = !supplierName;
    const headerByIndex = (index) => String(sourceColumns.find((column) => Number(column.index) === Number(index))?.header || '').trim();
    const headerList = document.getElementById('importSourceHeaders');
    if (headerList) {
      headerList.innerHTML = sourceColumns
        .map((column) => String(column.header || '').trim())
        .filter(Boolean)
        .map((header) => `<option value="${escapeHtml(header)}"></option>`)
        .join('');
    }
    tbody.innerHTML = cols.map((col) => {
      const multi = col.key === 'description_short' || col.key === 'description';
      let headerValues;
      if (Object.prototype.hasOwnProperty.call(profile.columns || {}, col.key)) {
        headerValues = (profile.columns[col.key] || []).map((ref) => String(ref?.header || '').trim() || headerByIndex(ref?.index));
      } else {
        const indices = multi && Array.isArray(state.compositeMapping[col.key]) ? state.compositeMapping[col.key] : [Number(state.mapping[col.key])];
        headerValues = indices.filter((index) => index >= 0).map(headerByIndex);
      }
      headerValues = headerValues.filter(Boolean);
      const label = escapeHtml(col.name);
      const sourceControl = multi
        ? `<button type="button" class="btn btn-secondary cat-dd-trigger import-multi-trigger" data-import-multi="${escapeHtml(col.key)}" aria-haspopup="true" aria-label="Столбцы поставщика для ${label}"><span class="cat-dd-names">${headerValues.length ? escapeHtml(headerValues.join(', ')) : '<span class="muted">Выберите столбцы</span>'}</span><span class="template-menu-chevron" aria-hidden="true">▾</span></button>`
        : `<input class="input import-source-text" type="text" list="importSourceHeaders" autocomplete="off" data-import-target="${escapeHtml(col.key)}" aria-label="Название столбца поставщика для ${label}" value="${escapeHtml(headerValues[0] || '')}">`;
      return `
        <tr data-key="${escapeHtml(col.key)}">
          <td><div class="import-field-name">${escapeHtml(col.name || col.key)}</div></td>
          <td><div class="import-source-cell">${sourceControl}</div></td>
        </tr>
      `;
    }).join('');

    tbody.querySelectorAll('[data-import-target]').forEach(field => {
      field.addEventListener('change', onSupplierImportColumnChange);
    });
    tbody.querySelectorAll('tr[data-key]').forEach(tr => {
      tr.querySelectorAll('[data-field]').forEach(input => {
        input.addEventListener('change', onColumnFieldChange);
      });
      const delBtn = tr.querySelector('[data-action="delete-col"]');
      if (delBtn) delBtn.addEventListener('click', onDeleteColumn);
    });

    const hr = document.getElementById('settingHeaderRow');
    const il = document.getElementById('settingIncludeLegend');
    const lg = document.getElementById('settingLegendGap');
    if (hr) hr.value = cfg.settings?.header_row || 1;
    if (il) il.checked = !!cfg.settings?.include_legend;
    if (lg) lg.value = cfg.settings?.legend_gap_rows ?? 3;
    updateOutputDirectoryControls(cfg.settings?.output_directory || '');
    renderExportSettings();
    if (state.importMultiKey) renderImportMultiPopup();
    renderCategoryRows();
    renderSupplierRows();
    renderSupplierSettings();
    renderSelectedSupplierBadge();
    renderSupplierPicker();
  }

  function renderSupplierSettings() {
    const tbody = document.getElementById('supplierSettingsBody');
    const addButton = document.getElementById('btnAddSupplier');
    if (!tbody || !state.config) return;
    if (!Array.isArray(state.config.suppliers)) state.config.suppliers = [];
    if (!state.config.supplier_settings || typeof state.config.supplier_settings !== 'object') {
      state.config.supplier_settings = {};
    }
    const suppliers = state.config.suppliers;
    const weekdayOptions = [
      ['monday', 'Понедельник'], ['tuesday', 'Вторник'], ['wednesday', 'Среда'],
      ['thursday', 'Четверг'], ['friday', 'Пятница'], ['saturday', 'Суббота'], ['sunday', 'Воскресенье'],
    ];
    const option = (value, label, current) => `<option value="${value}" ${current === value ? 'selected' : ''}>${label}</option>`;
    tbody.innerHTML = suppliers.length ? suppliers.map((name, index) => {
      const selected = String(state.config.selected_supplier || '').toLowerCase() === String(name || '').toLowerCase();
      const rules = state.config.supplier_settings[name] || {};
      const leadTimeMode = rules.lead_time_mode === 'weekday' ? 'weekday' : 'days';
      const deliveryMode = rules.delivery_mode || '';
      const dimensionUnit = rules.dimension_unit || '';
      const weightUnit = rules.weight_unit || '';
      const stockSources = Array.isArray(rules.stock_sources) ? rules.stock_sources : [];
      const stockSourcesLabel = stockSources.length ? escapeHtml(stockSources.join(', ')) : '<span class="muted">Выберите из файла</span>';
      // Wholesale markup is the default source when nothing is chosen.
      const markupMode = rules.markup_mode || 'wholesale';
      const templateColumns = Array.isArray(rules.template_columns) ? rules.template_columns : [];
      const templateColumnsLabel = templateColumns.length ? `Выбрано столбцов: ${templateColumns.length}` : '<span class="muted">Выберите столбцы</span>';
      const weekdaySelect = weekdayOptions.map(([value, label]) => option(value, label, rules.lead_time_weekday || '')).join('');
      return `
        <tr data-supplier-index="${index}" class="${selected ? 'supplier-selected-row' : ''}">
          <td><input class="cell-input" type="text" data-supplier-field="name" value="${escapeHtml(name)}" placeholder="Например: Поставщик 1"></td>
          <td><div class="supplier-rule-stack">
            <select class="input supplier-setting-control" data-supplier-field="lead_time_mode" aria-label="Тип срока поставки">
              ${option('days', 'Через количество дней', leadTimeMode)}
              ${option('weekday', 'В день недели', leadTimeMode)}
            </select>
            <input class="input supplier-setting-control supplier-rule-value ${leadTimeMode === 'days' ? '' : 'hidden'}" type="number" min="0" step="1" inputmode="numeric" data-supplier-field="lead_time_days" value="${escapeHtml(rules.lead_time_days || '')}" placeholder="Например: 3" aria-label="Количество дней">
            <select class="input supplier-setting-control supplier-rule-value ${leadTimeMode === 'weekday' ? '' : 'hidden'}" data-supplier-field="lead_time_weekday" aria-label="День недели">
              <option value="">Выберите день</option>${weekdaySelect}
            </select>
          </div></td>
          <td><div class="supplier-rule-stack">
            <select class="input supplier-setting-control" data-supplier-field="delivery_mode" aria-label="Условия доставки">
              <option value="">Выберите вариант</option>
              ${option('free', 'Бесплатно', deliveryMode)}
              ${option('free_from', 'Бесплатно от суммы', deliveryMode)}
              ${option('paid', 'Стоимость доставки', deliveryMode)}
              ${option('manager', 'Уточнять у менеджера', deliveryMode)}
            </select>
            <input class="input supplier-setting-control supplier-rule-value ${deliveryMode === 'free_from' ? '' : 'hidden'}" type="text" inputmode="decimal" data-supplier-field="free_delivery_from" value="${escapeHtml(rules.free_delivery_from || '')}" placeholder="Сумма, руб." aria-label="Сумма бесплатной доставки">
            <input class="input supplier-setting-control supplier-rule-value ${deliveryMode === 'paid' ? '' : 'hidden'}" type="text" inputmode="decimal" data-supplier-field="delivery_cost" value="${escapeHtml(rules.delivery_cost || '')}" placeholder="Сумма, руб." aria-label="Стоимость доставки">
          </div></td>
          <td><select class="input supplier-setting-control" data-supplier-field="dimension_unit" aria-label="Размерные единицы">
            <option value="">Не добавлять</option>
            ${option('mm', 'мм.', dimensionUnit)}
            ${option('cm', 'см.', dimensionUnit)}
            ${option('meter', 'метра', dimensionUnit)}
          </select></td>
          <td><select class="input supplier-setting-control" data-supplier-field="weight_unit" aria-label="Единица веса брутто">
            <option value="">Не добавлять</option>
            ${option('g', 'Гр.', weightUnit)}
            ${option('kg', 'Кг.', weightUnit)}
          </select></td>
          <td class="col-supplier-markup"><div class="supplier-stock-pair">
            <select class="input supplier-setting-control" data-supplier-field="markup_mode" aria-label="Источник розничной цены">
              ${option('wholesale', 'Оптовая цена', markupMode)}
              ${option('retail', 'Розничная цена', markupMode)}
            </select>
            <input class="input supplier-setting-control ${markupMode === 'retail' ? 'hidden' : ''}" type="text" inputmode="decimal" data-supplier-field="markup_percent" value="${escapeHtml(rules.markup_percent || '')}" placeholder="Наценка, %" aria-label="Процент наценки">
          </div></td>
          <td><div class="supplier-stock-pair">
            <div class="input supplier-setting-control stock-fixed-label" aria-label="Настраивается только «Нет в наличии»">Нет в наличии</div>
            <button type="button" class="btn btn-secondary cat-dd-trigger stock-sources-trigger" data-stock-sources="${index}" aria-haspopup="true" aria-label="Тексты из столбца остатков файла"><span class="cat-dd-names">${stockSourcesLabel}</span><span class="template-menu-chevron" aria-hidden="true">▾</span></button>
          </div></td>
          <td class="col-supplier-template"><button type="button" class="btn btn-secondary cat-dd-trigger template-columns-trigger" data-template-columns="${index}" aria-haspopup="true" aria-label="Столбцы, которые запоминаются в шаблон"><span class="cat-dd-names">${templateColumnsLabel}</span><span class="template-menu-chevron" aria-hidden="true">▾</span></button></td>
          <td class="supplier-tools-cell"><button type="button" class="btn btn-secondary btn-small supplier-import-config-btn" data-action="configure-import">Настройка загрузки</button></td>
          <td style="text-align:center"><button type="button" class="btn btn-ghost category-remove-btn" data-action="remove-supplier" title="Удалить поставщика" aria-label="Удалить поставщика">×</button></td>
        </tr>
      `;
    }).join('') : '<tr><td colspan="10" class="category-settings-empty">Пока нет поставщиков. Нажмите «Добавить поставщика».</td></tr>';

    tbody.querySelectorAll('[data-supplier-field="name"]').forEach((input) => {
      input.addEventListener('change', onSupplierNameChange);
    });
    tbody.querySelectorAll('[data-supplier-field]:not([data-supplier-field="name"])').forEach((input) => {
      input.addEventListener('change', onSupplierRuleChange);
    });
    tbody.querySelectorAll('[data-action="configure-import"]').forEach((button) => {
      button.addEventListener('click', onConfigureSupplierImport);
    });
    tbody.querySelectorAll('[data-action="remove-supplier"]').forEach((button) => {
      button.addEventListener('click', onRemoveSupplier);
    });
    if (addButton) addButton.onclick = addSupplier;
    if (state.stockPopupIndex != null) renderStockPopup();
    if (templateColumnsPopupIndex != null) renderTemplateColumnsPopup();
  }

  // ---------- «Настройка поставщиков»: столбцы, которые запоминаются в шаблон ----------
  // The button opens a floating list of the table's columns with checkboxes; the checked keys
  // are saved as supplier_settings[поставщик].template_columns.
  let templateColumnsPopupIndex = null;
  let templateColumnsPopupEl = null;

  function closeTemplateColumnsPopup() {
    templateColumnsPopupIndex = null;
    if (templateColumnsPopupEl) templateColumnsPopupEl.remove();
    templateColumnsPopupEl = null;
  }

  function renderTemplateColumnsPopup() {
    const index = templateColumnsPopupIndex;
    const anchor = index == null ? null : document.querySelector(`#supplierSettingsBody [data-template-columns="${index}"]`);
    if (!anchor) { closeTemplateColumnsPopup(); return; }
    if (!templateColumnsPopupEl) {
      templateColumnsPopupEl = document.createElement('div');
      templateColumnsPopupEl.className = 'template-menu cat-dd-popup template-columns-popup';
      templateColumnsPopupEl.setAttribute('role', 'group');
      document.body.appendChild(templateColumnsPopupEl);
    }
    const name = state.config?.suppliers?.[index];
    const rules = (state.config?.supplier_settings || {})[name] || {};
    const chosen = new Set(Array.isArray(rules.template_columns) ? rules.template_columns : []);
    const items = getTargetColumnsForTable().map((column) => `
      <label class="import-multi-item"><input type="checkbox" data-tpl-check="${escapeHtml(column.key)}"${chosen.has(column.key) ? ' checked' : ''}><span>${escapeHtml(column.name || column.key)}</span></label>`).join('');
    templateColumnsPopupEl.innerHTML = items || '<div class="template-current-label">Столбцы таблицы не настроены.</div>';
    placeFloatingPanel(templateColumnsPopupEl, anchor);
  }

  function initTemplateColumnsPopup() {
    const tbody = $('supplierSettingsBody');
    if (!tbody) return;
    tbody.addEventListener('click', (event) => {
      const button = event.target.closest('[data-template-columns]');
      if (!button) return;
      const index = Number(button.dataset.templateColumns);
      if (templateColumnsPopupIndex === index) { closeTemplateColumnsPopup(); return; }
      templateColumnsPopupIndex = index;
      renderTemplateColumnsPopup();
    });
    document.addEventListener('change', (event) => {
      if (!templateColumnsPopupEl || !event.target.matches?.('[data-tpl-check]')) return;
      const name = state.config?.suppliers?.[templateColumnsPopupIndex];
      if (!name) return;
      const keys = [...templateColumnsPopupEl.querySelectorAll('[data-tpl-check]:checked')].map(input => input.dataset.tplCheck);
      const allRules = state.config.supplier_settings || (state.config.supplier_settings = {});
      const rules = allRules[name] || (allRules[name] = {});
      rules.template_columns = keys;
      markConfigDirty();
      renderSupplierSettings();
    });
    document.addEventListener('mousedown', (event) => {
      if (!templateColumnsPopupEl) return;
      if (templateColumnsPopupEl.contains(event.target) || event.target.closest?.('[data-template-columns]')) return;
      closeTemplateColumnsPopup();
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && templateColumnsPopupEl) closeTemplateColumnsPopup();
    });
    window.addEventListener('resize', () => closeTemplateColumnsPopup());
  }

  // ---------- «Настройка поставщиков»: тексты остатков из файла (несколько значений) ----------
  // Кнопка в столбце «Настройка остатков» открывает панель с флажками: все значения
  // столбца «остаток товаров» из загруженного файла. Выбранные значения пишутся в
  // supplier_settings[поставщик].stock_sources и заменяются на 1 или 0 при выгрузке.
  let stockPopupEl = null;
  const stockValuesCache = { key: '', values: [] };

  function closeStockPopup() {
    state.stockPopupIndex = null;
    if (stockPopupEl) stockPopupEl.remove();
    stockPopupEl = null;
  }

  async function loadStockSourceValues(columnIndex) {
    const key = [state.sourceToken, getSelectedSheet(), getHeaderRow(), columnIndex].join('|');
    if (stockValuesCache.key === key) return stockValuesCache.values;
    const query = new URLSearchParams({
      source_token: state.sourceToken,
      column_index: String(columnIndex),
      header_row: String(getHeaderRow()),
      sheet_name: getSelectedSheet(),
    });
    const result = await api('/api/categories?' + query.toString());
    const values = Array.isArray(result.categories) ? result.categories.map(v => String(v || '').trim()).filter(Boolean) : [];
    stockValuesCache.key = key;
    stockValuesCache.values = values;
    return values;
  }

  async function renderStockPopup() {
    const index = state.stockPopupIndex;
    const anchor = index == null ? null : document.querySelector(`#supplierSettingsBody [data-stock-sources="${index}"]`);
    if (!anchor) { closeStockPopup(); return; }
    if (!stockPopupEl) {
      stockPopupEl = document.createElement('div');
      stockPopupEl.className = 'template-menu cat-dd-popup stock-sources-popup';
      stockPopupEl.setAttribute('role', 'group');
      document.body.appendChild(stockPopupEl);
    }
    const name = state.config?.suppliers?.[index];
    const rules = (state.config?.supplier_settings || {})[name] || {};
    const chosen = Array.isArray(rules.stock_sources) ? rules.stock_sources : [];
    const columnIndex = getFilterSourceIndex('warehouse_all');
    if (!state.sourceToken || columnIndex < 0) {
      stockPopupEl.innerHTML = '<div class="template-current-label">Сначала загрузите файл поставщика: в нём должен быть столбец «остаток товаров» (сопоставьте его в «Настройка загрузки»).</div>';
      placeFloatingPanel(stockPopupEl, anchor);
      return;
    }
    // Cached values are drawn at once, so a re-render does not flash a loading text.
    const cacheKey = [state.sourceToken, getSelectedSheet(), getHeaderRow(), columnIndex].join('|');
    let values = stockValuesCache.key === cacheKey ? stockValuesCache.values : null;
    if (!values) {
      stockPopupEl.innerHTML = '<div class="template-current-label">Загрузка значений…</div>';
      placeFloatingPanel(stockPopupEl, anchor);
    }
    try {
      if (!values) values = await loadStockSourceValues(columnIndex);
    } catch (err) {
      if (state.stockPopupIndex !== index) return;
      stockPopupEl.innerHTML = `<div class="template-current-label">${escapeHtml(err.message)}</div>`;
      placeFloatingPanel(stockPopupEl, anchor);
      return;
    }
    if (state.stockPopupIndex !== index) return;
    // Values already chosen stay in the list even if the file no longer contains them.
    const seen = new Map();
    [...values, ...chosen].forEach(value => {
      const key = normalizeForCompare(value);
      if (value && !seen.has(key)) seen.set(key, value);
    });
    const selected = new Set(chosen.map(value => normalizeForCompare(value)));
    const items = [...seen.values()].map(value => `
      <label class="import-multi-item"><input type="checkbox" data-stock-check="${escapeHtml(value)}"${selected.has(normalizeForCompare(value)) ? ' checked' : ''}><span>${escapeHtml(value)}</span></label>`).join('');
    stockPopupEl.innerHTML = items || '<div class="template-current-label">В столбце «остаток товаров» нет значений.</div>';
    placeFloatingPanel(stockPopupEl, anchor);
  }

  function initStockPopup() {
    const tbody = $('supplierSettingsBody');
    if (!tbody) return;
    tbody.addEventListener('click', (event) => {
      const button = event.target.closest('[data-stock-sources]');
      if (!button) return;
      const index = Number(button.dataset.stockSources);
      if (state.stockPopupIndex === index) { closeStockPopup(); return; }
      state.stockPopupIndex = index;
      renderStockPopup();
    });
    document.addEventListener('change', (event) => {
      if (!stockPopupEl || !event.target.matches?.('[data-stock-check]')) return;
      const index = state.stockPopupIndex;
      const name = state.config?.suppliers?.[index];
      if (!name) return;
      const values = [...stockPopupEl.querySelectorAll('[data-stock-check]')].map(input => input.dataset.stockCheck);
      const checked = new Set([...stockPopupEl.querySelectorAll('[data-stock-check]:checked')].map(input => normalizeForCompare(input.dataset.stockCheck)));
      const allRules = state.config.supplier_settings || (state.config.supplier_settings = {});
      const rules = allRules[name] || (allRules[name] = {});
      rules.stock_sources = values.filter(value => checked.has(normalizeForCompare(value)));
      markConfigDirty();
      renderSupplierSettings();
    });
    document.addEventListener('mousedown', (event) => {
      if (!stockPopupEl) return;
      if (stockPopupEl.contains(event.target) || event.target.closest?.('[data-stock-sources]')) return;
      closeStockPopup();
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && stockPopupEl) closeStockPopup();
    });
    window.addEventListener('scroll', () => {
      const anchor = state.stockPopupIndex == null ? null : document.querySelector(`#supplierSettingsBody [data-stock-sources="${state.stockPopupIndex}"]`);
      if (stockPopupEl && anchor) placeFloatingPanel(stockPopupEl, anchor);
    }, true);
    window.addEventListener('resize', () => closeStockPopup());
  }

  function onSupplierRuleChange(event) {
    const row = event.target.closest('[data-supplier-index]');
    const index = Number(row?.getAttribute('data-supplier-index'));
    const name = state.config?.suppliers?.[index];
    const field = event.target.dataset.supplierField;
    if (!name || !field) return;
    const allRules = state.config.supplier_settings || (state.config.supplier_settings = {});
    const rules = allRules[name] || (allRules[name] = {});
    rules[field] = String(event.target.value || '').trim();
    if (field === 'markup_percent' && rules[field] !== '' && !/^[0-9]+(?:[.,][0-9]+)?$/.test(rules[field])) {
      showToast('Наценка — число в процентах, например 20.', 'error');
      rules[field] = '';
      renderSupplierSettings();
      return;
    }
    if (field === 'lead_time_mode' || field === 'delivery_mode' || field === 'markup_mode') {
      renderSupplierSettings();
    }
    renderDataTable();
    markConfigDirty();
  }

  function addSupplier() {
    if (!state.config) return;
    const name = String(prompt('Введите название поставщика:') || '').trim();
    if (!name) return;
    if (!Array.isArray(state.config.suppliers)) state.config.suppliers = [];
    if (state.config.suppliers.some((item) => String(item).trim().toLowerCase() === name.toLowerCase())) {
      showToast('Поставщик с таким названием уже есть', 'error');
      return;
    }
    state.config.suppliers.push(name);
    const selectAsCurrent = !String(state.config.selected_supplier || '').trim();
    if (selectAsCurrent) {
      state.config.selected_supplier = name;
      state.templateSupplier = name;
    }
    renderSupplierSettings();
    renderSupplierPicker();
    markConfigDirty();
    if (selectAsCurrent) void loadTemplate(name, true);
  }

  function onSupplierNameChange(event) {
    const row = event.target.closest('[data-supplier-index]');
    const index = Number(row?.getAttribute('data-supplier-index'));
    const suppliers = state.config?.suppliers;
    if (!Number.isInteger(index) || !suppliers?.[index]) return;
    const previous = suppliers[index];
    const next = String(event.target.value || '').trim();
    if (!next) {
      event.target.value = previous;
      showToast('Название поставщика не может быть пустым', 'error');
      return;
    }
    if (suppliers.some((item, itemIndex) => itemIndex !== index && String(item).trim().toLowerCase() === next.toLowerCase())) {
      event.target.value = previous;
      showToast('Поставщик с таким названием уже есть', 'error');
      return;
    }
    const renamingCurrentTemplate = String(state.templateSupplier || '').toLowerCase() === String(previous).toLowerCase();
    suppliers[index] = next;
    const supplierSettings = state.config.supplier_settings || (state.config.supplier_settings = {});
    if (supplierSettings[previous]) {
      supplierSettings[next] = supplierSettings[previous];
      delete supplierSettings[previous];
    }
    const importProfiles = state.config.supplier_import_profiles || (state.config.supplier_import_profiles = {});
    if (importProfiles[previous]) {
      importProfiles[next] = importProfiles[previous];
      delete importProfiles[previous];
    }
    const subcategoryProfiles = state.config.supplier_subcategory_mappings || (state.config.supplier_subcategory_mappings = {});
    if (subcategoryProfiles[previous]) {
      subcategoryProfiles[next] = subcategoryProfiles[previous];
      delete subcategoryProfiles[previous];
    }
    if (String(state.importSettingsSupplier || '').toLowerCase() === String(previous).toLowerCase()) state.importSettingsSupplier = next;
    if (String(state.config.selected_supplier || '').toLowerCase() === String(previous).toLowerCase()) {
      state.config.selected_supplier = next;
    }
    if (renamingCurrentTemplate) {
      state.templateSupplier = next;
      if (state.templateItems.length) {
        state.templateDirty = true;
        state.templateRevision++;
      }
    }
    renderSupplierSettings();
    renderSelectedSupplierBadge();
    renderSupplierPicker();
    renderDataTable();
    renderConfig();
    markConfigDirty();
    if (state.templateDirty) scheduleTemplateSave();
  }

  function onConfigureSupplierImport(event) {
    const row = event.currentTarget.closest('[data-supplier-index]');
    const index = Number(row?.getAttribute('data-supplier-index'));
    const name = state.config?.suppliers?.[index];
    if (!name) return;
    openSupplierImportDialog(name);
    if (!getCurrentImportSourceColumns(name).length) {
      showToast('Загрузите пример файла этого поставщика, затем выберите исходные столбцы.', 'warn');
    }
  }

  function onSelectSupplier(event) {
    const row = event.currentTarget.closest('[data-supplier-index]');
    const index = Number(row?.getAttribute('data-supplier-index'));
    const name = state.config?.suppliers?.[index];
    if (name) selectActiveSupplier(name);
  }

  function onRemoveSupplier(event) {
    const row = event.currentTarget.closest('[data-supplier-index]');
    const index = Number(row?.getAttribute('data-supplier-index'));
    const name = state.config?.suppliers?.[index];
    if (!name) return;
    if (!confirm('Удалить поставщика «' + name + '»?')) return;
    state.config.suppliers.splice(index, 1);
    if (state.config.supplier_settings) delete state.config.supplier_settings[name];
    if (state.config.supplier_import_profiles) delete state.config.supplier_import_profiles[name];
    if (state.config.supplier_subcategory_mappings) delete state.config.supplier_subcategory_mappings[name];
    if (String(state.importSettingsSupplier || '').toLowerCase() === String(name).toLowerCase()) state.importSettingsSupplier = '';
    if (String(state.config.selected_supplier || '').toLowerCase() === String(name).toLowerCase()) {
      state.config.selected_supplier = '';
    }
    if (String(state.templateSupplier || '').toLowerCase() === String(name).toLowerCase()) {
      state.templateSupplier = state.config.selected_supplier || state.config.suppliers[0] || '';
      state.templateDate = '';
      setTemplateItems([], false);
      state.templateLoaded = false;
    }
    renderSupplierSettings();
    renderSelectedSupplierBadge();
    renderSupplierPicker();
    renderDataTable();
    renderConfig();
    markConfigDirty();
    if (state.templateSupplier) void loadTemplate(state.templateSupplier, true);
  }

  function renderSelectedSupplierBadge() {
    const badge = document.getElementById('selectedSupplierBadge');
    if (!badge) return;
    const selected = String(state.config?.selected_supplier || '').trim();
    badge.textContent = selected ? 'Поставщик: ' + selected : '';
    badge.classList.toggle('hidden', !selected);
    badge.title = selected ? 'Для выгрузки используются настройки выбранного поставщика' : '';
  }

  // Category and subcategory replacements are stored per supplier. A supplier without
  // its own entry uses the shared lists (older configs); its first edit copies them.
  // ---------- Настройка категорий (общая таблица): категория -> подкатегории ----------
  function getCategoryTree() {
    if (!state.config) return [];
    if (!Array.isArray(state.config.category_tree)) state.config.category_tree = [];
    return state.config.category_tree;
  }

  function getAllTreeSubcategories() {
    const seen = new Map();
    getCategoryTree().forEach(item => (item.subcategories || []).forEach(sub => {
      const key = normalizeForCompare(sub);
      if (key && !seen.has(key)) seen.set(key, sub);
    }));
    return [...seen.values()].sort((a, b) => a.localeCompare(b, 'ru', { sensitivity: 'base' }));
  }

  function findTreeCategoryOfSubcategory(subcategory) {
    const key = normalizeForCompare(subcategory);
    if (!key) return '';
    const item = getCategoryTree().find(entry => (entry.subcategories || []).some(sub => normalizeForCompare(sub) === key));
    return item ? item.category : '';
  }

  // Subcategories allowed under a category (used by the row category editor).
  function getSupplierSubcategories(category) {
    const key = normalizeForCompare(category);
    if (!key) return [];
    const item = getCategoryTree().find(entry => normalizeForCompare(entry.category) === key);
    return Array.isArray(item?.subcategories) ? item.subcategories.slice() : [];
  }

  // Buttons are bound directly after each render: the table-level delegated click
  // handler did not reach these buttons in the desktop window.
  // ---------- Подкатегории поставщика: строка из файла -> подкатегория из таблицы категорий ----------
  function supplierSubcategoryList(supplier, create) {
    if (!state.config || !supplier) return [];
    if (!state.config.supplier_subcategory_mappings || typeof state.config.supplier_subcategory_mappings !== 'object') {
      state.config.supplier_subcategory_mappings = {};
    }
    const map = state.config.supplier_subcategory_mappings;
    let key = Object.keys(map).find(name => name.trim().toLowerCase() === String(supplier).trim().toLowerCase());
    if (key === undefined) {
      if (!create) return [];
      key = supplier;
      map[key] = [];
    }
    if (!Array.isArray(map[key])) map[key] = [];
    return map[key];
  }

  // ---------- «Настройка категорий» ----------
  // Слева — название категории (вводит пользователь). Справа — одна кнопка-триггер в строке
  // (строка не растёт), по клику открывается плавающая панель в стиле меню «Шаблон»
  // со списком подкатегорий этой категории (тоже вводит пользователь).
  // Данные: state.config.category_tree = [{category, subcategories: [...]}].
  let catPopupEl = null;

  function categoryRows() {
    if (!Array.isArray(state.categoryRows)) {
      state.categoryRows = (state.config?.category_tree || []).map(item => ({
        category: item.category || '',
        subcategories: [...(item.subcategories || [])],
      }));
    }
    return state.categoryRows;
  }

  function subcategoryOptions() {
    const seen = new Map();
    categoryRows().forEach(row => row.subcategories.forEach(sub => {
      const value = String(sub || '').trim();
      const key = normalizeForCompare(value);
      if (value && !seen.has(key)) seen.set(key, value);
    }));
    return [...seen.values()].sort((a, b) => a.localeCompare(b, 'ru', { sensitivity: 'base' }));
  }

  // Writes the table into config.category_tree; rows without a category are not saved.
  function syncCategoryTree() {
    state.config.category_tree = categoryRows()
      .map(row => ({
        category: String(row.category || '').trim(),
        subcategories: row.subcategories.map(sub => String(sub || '').trim()).filter(Boolean),
      }))
      .filter(item => item.category);
  }

  function closeCategoryPopup() {
    state.openCategoryRow = null;
    state.catSubMove = null;
    if (catPopupEl) catPopupEl.remove();
    catPopupEl = null;
  }

  // Choice of the category that receives a moved subcategory (all other named categories).
  function categoryMoveTargetsHtml(index, subIndex) {
    const targets = categoryRows()
      .map((item, targetIndex) => ({ item, targetIndex }))
      .filter(({ item, targetIndex }) => targetIndex !== index && String(item.category || '').trim());
    if (!targets.length) return '<div class="cat-dd-move"><span class="muted">Других категорий пока нет</span></div>';
    const options = targets.map(({ item, targetIndex }) =>
      `<option value="${targetIndex}">${escapeHtml(item.category)}</option>`).join('');
    return `<div class="cat-dd-move"><span>Перенести в:</span><select class="cell-input" data-cat-sub-target="${subIndex}" aria-label="Категория для переноса"><option value="" selected disabled>Выберите категорию</option>${options}</select></div>`;
  }

  function categoryPopupHtml(row, index) {
    const items = row.subcategories.map((sub, i) => `
        <div class="cat-dd-item"><span class="cat-dd-item-name">${escapeHtml(sub)}</span><span class="cat-dd-item-actions"><button type="button" class="btn btn-ghost btn-small" data-cat-sub-move="${i}" title="Перенести в другую категорию">Перенести</button><button type="button" class="tree-chip-remove" data-cat-sub-remove="${i}" aria-label="Удалить подкатегорию" title="Удалить">×</button></span></div>${state.catSubMove === i ? categoryMoveTargetsHtml(index, i) : ''}`).join('');
    return `
      ${row.subcategories.length ? `<div class="cat-dd-list">${items}</div>` : '<div class="template-current-label">Подкатегорий пока нет</div>'}
      <div class="cat-dd-add">
        <input class="cell-input" type="text" data-cat-sub-input placeholder="Новая подкатегория">
        <button type="button" class="btn btn-secondary btn-small" data-cat-sub-add>Добавить</button>
      </div>`;
  }

  // Places the popup under its trigger button (above it if there is no room below).
  function positionCategoryPopup() {
    if (!catPopupEl || state.openCategoryRow === null) return;
    const anchor = document.querySelector(`#categoryRowsBody [data-cat-toggle="${state.openCategoryRow}"]`);
    if (!anchor) { closeCategoryPopup(); return; }
    const rect = anchor.getBoundingClientRect();
    const width = Math.max(rect.width, 280);
    const height = catPopupEl.offsetHeight || 200;
    const spaceBelow = window.innerHeight - rect.bottom;
    const top = spaceBelow >= height + 8 || spaceBelow >= rect.top
      ? rect.bottom + 4
      : Math.max(8, rect.top - height - 4);
    catPopupEl.style.top = `${top}px`;
    catPopupEl.style.left = `${Math.min(rect.left, window.innerWidth - width - 8)}px`;
    catPopupEl.style.width = `${width}px`;
  }

  // Re-draws the popup content for the open row (keeps it open across add/remove).
  function renderCategoryPopup() {
    const index = state.openCategoryRow;
    const row = index === null ? null : categoryRows()[index];
    if (!row) { closeCategoryPopup(); return; }
    if (!catPopupEl) {
      catPopupEl = document.createElement('div');
      catPopupEl.className = 'template-menu cat-dd-popup';
      catPopupEl.setAttribute('role', 'group');
      catPopupEl.setAttribute('aria-label', 'Подкатегории категории');
      document.body.appendChild(catPopupEl);
    }
    catPopupEl.innerHTML = categoryPopupHtml(row, index);
    positionCategoryPopup();
  }

  function renderCategoryRows() {
    const tbody = $('categoryRowsBody');
    if (!tbody || !state.config) return;
    const rows = categoryRows();
    // The table always has at least one editable row; a blank row is not written to the tree.
    if (!rows.length) rows.push({ category: '', subcategories: [] });
    if (state.openCategoryRow !== null && !rows[state.openCategoryRow]) closeCategoryPopup();
    tbody.innerHTML = rows.length ? rows.map((row, index) => {
      const names = row.subcategories.map(sub => escapeHtml(sub)).join(', ');
      const summary = names || '<span class="muted">Выберите или добавьте подкатегории</span>';
      return `
      <tr data-cat-row="${index}">
        <td><input class="cell-input" type="text" data-cat-field="category" value="${escapeHtml(row.category)}" placeholder="Например: Обувь"></td>
        <td class="cat-dd-cell"><button type="button" class="btn btn-secondary cat-dd-trigger" data-cat-toggle="${index}" aria-haspopup="true" aria-expanded="${state.openCategoryRow === index}"><span class="cat-dd-names">${summary}</span><span class="template-menu-chevron" aria-hidden="true">▾</span></button></td>
        <td><button type="button" class="btn btn-ghost category-remove-btn" data-cat-remove="${index}" title="Удалить категорию" aria-label="Удалить категорию">×</button></td>
      </tr>`;
    }).join('') : '<tr><td colspan="3" class="category-settings-empty">Пока пусто. Нажмите «Добавить подкатегорию».</td></tr>';
    renderCategoryPopup();
  }

  // Moves one saved subcategory to another category; a duplicate name in the target is refused.
  function moveSubcategory(fromIndex, subIndex, toIndex) {
    const from = categoryRows()[fromIndex];
    const to = categoryRows()[toIndex];
    const sub = from?.subcategories[subIndex];
    if (!from || !to || sub === undefined || fromIndex === toIndex) return;
    if (to.subcategories.some(item => normalizeForCompare(item) === normalizeForCompare(sub))) {
      showToast('В категории «' + to.category + '» уже есть подкатегория «' + sub + '».', 'error');
      return;
    }
    from.subcategories.splice(subIndex, 1);
    to.subcategories.push(sub);
    state.catSubMove = null;
    syncCategoryTree();
    markConfigDirty();
    closeCategoryPopup();
    renderCategoryRows();
  }

  function initCategoryRows() {
    const tbody = $('categoryRowsBody');
    const addButton = $('btnAddCategoryRow');
    if (!tbody || !addButton) return;
    const rowIndexOf = (el) => Number(el.closest('[data-cat-row]')?.dataset.catRow);

    addButton.addEventListener('click', () => {
      closeCategoryPopup();
      categoryRows().push({ category: '', subcategories: [] });
      renderCategoryRows();
      const inputs = tbody.querySelectorAll('[data-cat-field="category"]');
      inputs[inputs.length - 1]?.focus();
    });

    // Typing a category name only updates the state; no re-render, so the field keeps focus.
    tbody.addEventListener('input', (event) => {
      const input = event.target.closest('[data-cat-field="category"]');
      if (!input) return;
      const row = categoryRows()[rowIndexOf(input)];
      if (!row) return;
      row.category = input.value;
      syncCategoryTree();
      markConfigDirty();
    });

    tbody.addEventListener('click', (event) => {
      const button = event.target.closest('button[data-cat-toggle], button[data-cat-remove]');
      if (!button) return;
      if (button.hasAttribute('data-cat-toggle')) {
        const index = Number(button.dataset.catToggle);
        if (state.openCategoryRow === index) { closeCategoryPopup(); return; }
        state.openCategoryRow = index;
        tbody.querySelectorAll('[data-cat-toggle]').forEach(b => b.setAttribute('aria-expanded', String(b === button)));
        renderCategoryPopup();
        catPopupEl?.querySelector('[data-cat-sub-input]')?.focus();
        return;
      }
      const removeIndex = Number(button.dataset.catRemove);
      const removed = categoryRows()[removeIndex];
      if (removed && (String(removed.category || '').trim() || removed.subcategories.length)) {
        const name = String(removed.category || '').trim() || 'без названия';
        const subCount = removed.subcategories.length;
        const detail = subCount ? ' и ' + subCount + ' подкатегори' + (subCount === 1 ? 'ю' : (subCount < 5 ? 'и' : 'й')) : '';
        if (!window.confirm('Удалить категорию «' + name + '»' + detail + '?')) return;
      }
      closeCategoryPopup();
      categoryRows().splice(removeIndex, 1);
      syncCategoryTree();
      markConfigDirty();
      renderCategoryRows();
    });

    function addSubcategory() {
      const index = state.openCategoryRow;
      const row = index === null ? null : categoryRows()[index];
      const input = catPopupEl?.querySelector('[data-cat-sub-input]');
      if (!row || !input) return;
      const value = input.value.trim();
      if (!value) {
        showToast('Впишите подкатегорию.', 'error');
        input.focus();
        return;
      }
      if (row.subcategories.some(sub => normalizeForCompare(sub) === normalizeForCompare(value))) {
        showToast('Эта подкатегория уже есть в категории.', 'error');
        input.focus();
        return;
      }
      row.subcategories.push(value);
      syncCategoryTree();
      markConfigDirty();
      renderCategoryRows();
      catPopupEl?.querySelector('[data-cat-sub-input]')?.focus();
    }

    // The popup lives in <body>, so its clicks are handled here, not in the table.
    document.addEventListener('click', (event) => {
      if (!catPopupEl) return;
      const button = event.target.closest('button');
      if (!button || !catPopupEl.contains(button)) return;
      if (button.hasAttribute('data-cat-sub-add')) {
        addSubcategory();
        return;
      }
      if (button.hasAttribute('data-cat-sub-move')) {
        const index = Number(button.dataset.catSubMove);
        state.catSubMove = state.catSubMove === index ? null : index;
        renderCategoryPopup();
        catPopupEl?.querySelector('[data-cat-sub-target]')?.focus();
        return;
      }
      if (button.hasAttribute('data-cat-sub-remove')) {
        const row = categoryRows()[state.openCategoryRow];
        const subIndex = Number(button.dataset.catSubRemove);
        if (!row || row.subcategories[subIndex] === undefined) return;
        if (!window.confirm('Удалить подкатегорию «' + row.subcategories[subIndex] + '»?')) return;
        row.subcategories.splice(subIndex, 1);
        state.catSubMove = null;
        syncCategoryTree();
        markConfigDirty();
        renderCategoryRows();
      }
    });
    document.addEventListener('change', (event) => {
      const select = event.target.closest?.('[data-cat-sub-target]');
      if (!select || !catPopupEl || state.openCategoryRow === null) return;
      if (select.value === '') return;
      moveSubcategory(state.openCategoryRow, Number(select.dataset.catSubTarget), Number(select.value));
    });
    document.addEventListener('keydown', (event) => {
      if (!catPopupEl) return;
      if (event.key === 'Escape') { closeCategoryPopup(); renderCategoryRows(); return; }
      if (event.key === 'Enter' && event.target.matches?.('[data-cat-sub-input]')) {
        event.preventDefault();
        addSubcategory();
      }
    });
    // Click outside the trigger and the popup closes it.
    document.addEventListener('mousedown', (event) => {
      if (!catPopupEl) return;
      if (catPopupEl.contains(event.target) || event.target.closest?.('[data-cat-toggle]')) return;
      closeCategoryPopup();
      renderCategoryRows();
    });
    // The popup is fixed to the viewport: follow the trigger on scroll, close on resize.
    window.addEventListener('scroll', () => positionCategoryPopup(), true);
    window.addEventListener('resize', () => { if (catPopupEl) { closeCategoryPopup(); renderCategoryRows(); } });
  }

  // ---------- «Настройка загрузки»: таблица «Подкатегории» поставщика ----------
  function currentSupplierName() {
    return String(state.importSettingsSupplier || state.config?.selected_supplier || '').trim();
  }

  // One table row = one subcategory of the programme and the file subcategories it replaces.
  // Storage keeps one mapping per file subcategory, so rows are grouped and expanded on save.
  function supplierRows() {
    const name = currentSupplierName();
    if (state.supplierRowsFor !== name || !Array.isArray(state.supplierRows)) {
      state.supplierRowsFor = name;
      const list = (state.config?.supplier_subcategory_mappings || {})[name] || [];
      const byTarget = new Map();
      list.forEach(m => {
        const source = String(m.source || '').trim();
        const subcategory = String(m.subcategory || '').trim();
        if (!source || !subcategory) return;
        const key = normalizeForCompare(subcategory);
        if (!byTarget.has(key)) byTarget.set(key, { sources: [], subcategory });
        byTarget.get(key).sources.push(source);
      });
      state.supplierRows = [...byTarget.values()];
    }
    return state.supplierRows;
  }

  // Saves only complete entries: a programme subcategory and at least one file subcategory.
  function saveSupplierRows() {
    const name = state.supplierRowsFor;
    if (!name) return;
    const clean = [];
    (state.supplierRows || []).forEach(row => {
      const subcategory = String(row.subcategory || '').trim();
      if (!subcategory) return;
      (row.sources || []).forEach(source => {
        const text = String(source || '').trim();
        if (text) clean.push({ source: text, subcategory });
      });
    });
    if (!state.config.supplier_subcategory_mappings || typeof state.config.supplier_subcategory_mappings !== 'object') {
      state.config.supplier_subcategory_mappings = {};
    }
    if (clean.length) state.config.supplier_subcategory_mappings[name] = clean;
    else delete state.config.supplier_subcategory_mappings[name];
  }

  // Values of the file's subcategory column (mapped «Подкатегория»), loaded once per file and column.
  function supplierSourceKey() {
    return JSON.stringify([state.sourceToken || '', getFilterSourceIndex('parentid_name2'), getHeaderRow(), getSelectedSheet()]);
  }

  async function loadSupplierSourceValues() {
    const key = supplierSourceKey();
    if (state.supplierSourceLoadedKey === key || state.supplierSourceLoading) return;
    const columnIndex = getFilterSourceIndex('parentid_name2');
    if (!state.sourceToken || columnIndex < 0) {
      state.supplierSourceValues = [];
      state.supplierSourceLoadedKey = key;
      renderSupplierRows();
      return;
    }
    state.supplierSourceLoading = true;
    try {
      const query = new URLSearchParams({
        source_token: state.sourceToken,
        column_index: String(columnIndex),
        header_row: String(getHeaderRow()),
        sheet_name: getSelectedSheet(),
      });
      const result = await api('/api/categories?' + query.toString());
      const values = Array.from(new Set((Array.isArray(result.categories) ? result.categories : [])
        .map(value => String(value ?? '').trim())
        .filter(Boolean)));
      values.sort((a, b) => a.localeCompare(b, 'ru', { numeric: true, sensitivity: 'base' }));
      state.supplierSourceValues = values;
      state.supplierSourceLoadedKey = key;
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      state.supplierSourceLoading = false;
    }
    renderSupplierRows();
  }

  // All file subcategories plus any saved ones that are no longer in the file.
  function supplierSourceOptions() {
    const seen = new Map();
    (state.supplierSourceValues || []).forEach(value => seen.set(normalizeForCompare(value), value));
    supplierRows().forEach(row => (row.sources || []).forEach(value => {
      const key = normalizeForCompare(value);
      if (!seen.has(key)) seen.set(key, value);
    }));
    return [...seen.values()].sort((a, b) => a.localeCompare(b, 'ru', { numeric: true, sensitivity: 'base' }));
  }

  function supplierSourceSummary(row) {
    if (row.sources && row.sources.length) return row.sources.map(sub => escapeHtml(sub)).join(', ');
    return '<span class="muted">Выберите подкатегории из файла</span>';
  }

  let supSrcPopupEl = null;
  let supSrcOpenRow = null;

  function closeSupplierSourcePopup() {
    supSrcOpenRow = null;
    if (supSrcPopupEl) supSrcPopupEl.remove();
    supSrcPopupEl = null;
  }

  function positionSupplierSourcePopup() {
    if (!supSrcPopupEl || supSrcOpenRow === null) return;
    const anchor = document.querySelector(`#supplierRowsBody [data-sup-src-toggle="${supSrcOpenRow}"]`);
    if (!anchor) { closeSupplierSourcePopup(); return; }
    const rect = anchor.getBoundingClientRect();
    const width = Math.max(rect.width, 280);
    const height = supSrcPopupEl.offsetHeight || 200;
    const spaceBelow = window.innerHeight - rect.bottom;
    const top = spaceBelow >= height + 8 || spaceBelow >= rect.top
      ? rect.bottom + 4
      : Math.max(8, rect.top - height - 4);
    supSrcPopupEl.style.top = `${top}px`;
    supSrcPopupEl.style.left = `${Math.max(8, Math.min(rect.left, window.innerWidth - width - 8))}px`;
    supSrcPopupEl.style.width = `${width}px`;
  }

  function renderSupplierSourcePopup() {
    const row = supSrcOpenRow === null ? null : supplierRows()[supSrcOpenRow];
    if (!row) { closeSupplierSourcePopup(); return; }
    if (!supSrcPopupEl) {
      supSrcPopupEl = document.createElement('div');
      supSrcPopupEl.className = 'template-menu cat-dd-popup';
      supSrcPopupEl.setAttribute('role', 'group');
      supSrcPopupEl.setAttribute('aria-label', 'Подкатегории из файла поставщика');
      document.body.appendChild(supSrcPopupEl);
    }
    const options = supplierSourceOptions();
    const selected = row.sources || [];
    const list = options.length
      ? options.map((value, index) => `
        <label class="cat-dd-check"><input type="checkbox" data-sup-src-check="${index}"${selected.some(item => normalizeForCompare(item) === normalizeForCompare(value)) ? ' checked' : ''}><span>${escapeHtml(value)}</span></label>`).join('')
      : '<div class="template-current-label">В файле нет подкатегорий. Загрузите файл и сопоставьте столбец «Подкатегория».</div>';
    supSrcPopupEl.innerHTML = `<div class="cat-dd-list">${list}</div>`;
    supSrcPopupEl.dataset.options = JSON.stringify(options);
    positionSupplierSourcePopup();
  }

  function renderSupplierRows() {
    const tbody = $('supplierRowsBody');
    if (!tbody || !state.config) return;
    const rows = supplierRows();
    const options = subcategoryOptions();
    if (!currentSupplierName()) {
      tbody.innerHTML = '<tr><td colspan="3" class="category-settings-empty">Сначала выберите поставщика.</td></tr>';
      closeSupplierSourcePopup();
      return;
    }
    tbody.innerHTML = rows.length ? rows.map((row, index) => {
      const list = row.subcategory && !options.some(sub => normalizeForCompare(sub) === normalizeForCompare(row.subcategory))
        ? [row.subcategory, ...options] : options;
      return `
      <tr data-sup-row="${index}">
        <td class="cat-dd-cell"><button type="button" class="btn btn-secondary cat-dd-trigger" data-sup-src-toggle="${index}" aria-haspopup="true" aria-expanded="${supSrcOpenRow === index}"><span class="cat-dd-names">${supplierSourceSummary(row)}</span><span class="template-menu-chevron" aria-hidden="true">▾</span></button></td>
        <td><select class="input sup-sub-select" data-sup-field="subcategory" title="${escapeHtml(row.subcategory)}">
          <option value="">— выберите подкатегорию —</option>
          ${list.map(sub => `<option value="${escapeHtml(sub)}" ${sub === row.subcategory ? 'selected' : ''}>${escapeHtml(sub)}</option>`).join('')}
        </select></td>
        <td><button type="button" class="btn btn-ghost category-remove-btn" data-sup-remove="${index}" title="Удалить строку" aria-label="Удалить строку">×</button></td>
      </tr>`;
    }).join('') : '<tr><td colspan="3" class="category-settings-empty">Пока пусто. Нажмите «Добавить подкатегорию».</td></tr>';
    tbody.querySelectorAll('[data-sup-field="subcategory"]').forEach((field) => {
      field.addEventListener('change', () => {
        const index = Number(field.closest('[data-sup-row]').dataset.supRow);
        if (!rows[index]) return;
        rows[index].subcategory = field.value;
        saveSupplierRows();
        markConfigDirty();
        renderSupplierRows();
      });
    });
    tbody.querySelectorAll('[data-sup-remove]').forEach((button) => {
      button.addEventListener('click', () => {
        closeSupplierSourcePopup();
        rows.splice(Number(button.dataset.supRemove), 1);
        saveSupplierRows();
        markConfigDirty();
        renderSupplierRows();
      });
    });
    renderSupplierSourcePopup();
    loadSupplierSourceValues();
  }

  // Checking a file subcategory moves it into this row; it can belong to one row only.
  function setSupplierSource(rowIndex, value, checked) {
    const rows = supplierRows();
    const row = rows[rowIndex];
    if (!row) return;
    const key = normalizeForCompare(value);
    rows.forEach(item => {
      item.sources = (item.sources || []).filter(source => checked ? (item !== row || normalizeForCompare(source) !== key) : normalizeForCompare(source) !== key);
    });
    if (checked) {
      row.sources.push(value);
    }
    saveSupplierRows();
    markConfigDirty();
    renderSupplierRows();
  }

  function initSupplierRows() {
    const button = $('btnAddSupplierRow');
    if (!button) return;
    button.addEventListener('click', () => {
      supplierRows().push({ sources: [], subcategory: '' });
      renderSupplierRows();
      const toggles = $('supplierRowsBody').querySelectorAll('[data-sup-src-toggle]');
      toggles[toggles.length - 1]?.focus();
    });

    const body = $('supplierRowsBody');
    body.addEventListener('click', (event) => {
      const toggle = event.target.closest('[data-sup-src-toggle]');
      if (!toggle) return;
      const index = Number(toggle.dataset.supSrcToggle);
      if (supSrcOpenRow === index) { closeSupplierSourcePopup(); renderSupplierRows(); return; }
      supSrcOpenRow = index;
      renderSupplierRows();
    });

    // The popup lives in <body>; its checkboxes are handled here.
    document.addEventListener('change', (event) => {
      const box = event.target.closest?.('[data-sup-src-check]');
      if (!box || !supSrcPopupEl || supSrcOpenRow === null) return;
      const options = JSON.parse(supSrcPopupEl.dataset.options || '[]');
      const value = options[Number(box.dataset.supSrcCheck)];
      if (value === undefined) return;
      setSupplierSource(supSrcOpenRow, value, box.checked);
    });
    document.addEventListener('mousedown', (event) => {
      if (!supSrcPopupEl) return;
      if (supSrcPopupEl.contains(event.target) || event.target.closest?.('[data-sup-src-toggle]')) return;
      closeSupplierSourcePopup();
      renderSupplierRows();
    });
    document.addEventListener('keydown', (event) => {
      if (supSrcPopupEl && event.key === 'Escape') { closeSupplierSourcePopup(); renderSupplierRows(); }
    });
    window.addEventListener('scroll', () => positionSupplierSourcePopup(), true);
    window.addEventListener('resize', () => { if (supSrcPopupEl) { closeSupplierSourcePopup(); renderSupplierRows(); } });
  }

  function openSupplierImportDialog(name) {
    state.importSettingsSupplier = name;
    renderConfig();
    loadSupplierSourceValues();
    $('supplierImportDialog').classList.remove('hidden');
  }

  function closeSupplierImportDialog() {
    closeImportMulti();
    closeSupplierSourcePopup();
    $('supplierImportDialog').classList.add('hidden');
  }

  function initSupplierImportDialog() {
    $('btnDoneSupplierImport').addEventListener('click', closeSupplierImportDialog);
    $('btnCloseSupplierImport').addEventListener('click', closeSupplierImportDialog);
    $('supplierImportDialog').addEventListener('mousedown', (event) => {
      if (event.target === $('supplierImportDialog')) closeSupplierImportDialog();
    });
  }

  function renderExportSettings() {
    const tbody = document.getElementById('exportSettingsBody');
    if (!tbody) return;
    const cfg = state.config;
    if (!cfg) { tbody.innerHTML = ''; return; }
    const cols = getColumnsSorted();
    tbody.innerHTML = cols.map((col) => {
      const checked = isExportEnabled(col) ? 'checked' : '';
      return `
        <tr data-key="${escapeHtml(col.key)}">
          <td style="text-align:center;"><input class="cell-input cell-input-num" type="number" min="1" step="1" value="${escapeHtml(col.order)}" data-field="order" aria-label="Номер столбца в выгрузке"></td>
          <td>${escapeHtml(col.name || col.key)}</td>
          <td style="text-align:center;">
            <input type="checkbox" data-export-field="export" ${checked}>
          </td>
        </tr>
      `;
    }).join('');

    tbody.querySelectorAll('[data-field="order"]').forEach(inp => {
      inp.addEventListener('change', onColumnFieldChange);
    });
    tbody.querySelectorAll('[data-export-field="export"]').forEach(inp => {
      inp.addEventListener('change', (e) => {
        const tr = e.target.closest('tr[data-key]');
        if (!tr) return;
        const key = tr.getAttribute('data-key');
        const idx = findColumnIndexByKey(key);
        if (idx < 0) return;
        state.config.columns[idx].export = !!e.target.checked;
        markConfigDirty();
      });
    });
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
      const newOrder = parseInt(input.value, 10);
      if (isNaN(newOrder) || newOrder < 1) {
        input.value = col.order;
        return;
      }
      // "Enter a number" ordering: move this column to desired position, then renumber 1..N.
      const cols = state.config.columns.slice().sort((a, b) => (a.order - b.order) || String(a.key).localeCompare(String(b.key), 'ru'));
      const from = cols.findIndex(c => c.key === col.key);
      if (from >= 0) {
        const [moved] = cols.splice(from, 1);
        const to = Math.max(0, Math.min(cols.length, newOrder - 1));
        cols.splice(to, 0, moved);
        cols.forEach((c, i) => { c.order = i + 1; });
        state.config.columns = cols;
      } else {
        col.order = newOrder;
      }
      markConfigDirty();
      renderDataTable();
      renderExportSettings();
      renderConfig();
      return;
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
    renderExportSettings();
    if (field === 'name') {
      // Name changed: table header + export list already refreshed; no need to rebuild settings form.
    }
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
      enabled: true,
    });
    renderConfig();
    renderDataTable();
    markConfigDirty();
  }

  let _saveTimer = null;
  let _saveChain = Promise.resolve();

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

  async function flushConfigSave(opts = {}) {
    clearTimeout(_saveTimer);
    _saveTimer = null;
    return saveConfig(opts);
  }

  function initSettingsSaveWindowBridge() {
    window.addEventListener('message', async (event) => {
      if (event.origin !== window.location.origin) return;
      const request = event.data;
      if (!request || request.type !== 'sayt-vigruzka:save-config' || typeof request.requestId !== 'string') return;
      if (!event.source || typeof event.source.postMessage !== 'function') return;

      let result;
      try {
        if (!state.config) await loadConfig();
        result = await flushConfigSave({ silent: true });
      } catch (error) {
        result = { ok: false, message: 'Не удалось сохранить настройки: ' + error.message };
      }
      try {
        event.source.postMessage({
          type: 'sayt-vigruzka:save-config-result',
          requestId: request.requestId,
          ok: !!(result && result.ok),
          message: (result && result.message) || 'Не удалось сохранить настройки',
        }, event.origin);
      } catch (_) {}
    });
  }

  function saveConfig(opts = {}) {
    const next = _saveChain.then(() => _saveConfigNow(opts), () => _saveConfigNow(opts));
    _saveChain = next.catch(() => {});
    return next;
  }

  async function _saveConfigNow(opts = {}) {
    const silent = !!opts.silent;
    try {
      const cfg = collectConfigFromUI();
      const res = await api('/api/config', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(cfg),
      });
      state.config = res.config;
      renderSelectedSupplierBadge();
      // Do not re-render the whole settings form on every autosave (it would disrupt typing).
      // Just keep the data table header and export settings in sync.
      renderDataTable();
      renderExportSettings();
      const statusEl = document.getElementById('configSaveStatus');
      if (res.warning) {
        if (statusEl) { statusEl.textContent = 'Применено (не сохранено на диск)'; statusEl.style.color = '#b07a00'; }
        showToast(res.warning, 'error');
        return { ok: false, message: res.warning };
      }
      if (statusEl) { statusEl.textContent = 'Сохранено'; statusEl.style.color = '#2e8b5e'; }
      if (!silent) showToast('Настройки сохранены', 'success');
      return { ok: true, message: 'Настройки сохранены' };
    } catch (err) {
      const message = 'Не удалось сохранить настройки: ' + err.message;
      showToast(message, 'error');
      return { ok: false, message };
    }
  }

  async function resetConfig() {
    if (!confirm('Сбросить настройки столбцов к шаблону по умолчанию? Текущие изменения будут потеряны.')) return;
    try {
      setBusy(true);
      const res = await api('/api/config/reset', { method: 'POST' });
      state.config = res.config;
      restoreColumnWidths(res.config);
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

  // ---------- Column value filters / category editing ----------
  function getFilterSourceIndex(targetKey) {
    if (!state.inspect) return -1;
    const value = state.mapping[targetKey];
    return (value !== undefined && value !== null && value >= 0) ? value : -1;
  }

  function getCategorySourceIndex() {
    return getFilterSourceIndex('parentid_name1');
  }

  function getFilterOptionsKey(targetKey) {
    return JSON.stringify([
      state.sourceToken || '',
      targetKey,
      getFilterSourceIndex(targetKey),
      getHeaderRow(),
      getSelectedSheet(),
      ['parentid_name1', 'parentid_name2'].includes(targetKey) ? getCategoryTree() : null,
      ['parentid_name1', 'parentid_name2'].includes(targetKey) ? supplierSubcategoryList(state.config?.selected_supplier, false) : null,
      ['parentid_name1', 'parentid_name2'].includes(targetKey) ? state.templateRevision : null,
    ]);
  }

  function getCategoryOptionsKey() {
    return getFilterOptionsKey(state.categoryPopoverFilterKey);
  }

  function mapConfiguredValue(value, targetKey) {
    const source = String(value ?? '');
    const normalized = normalizeForCompare(source);
    if (!normalized) return source;
    if (targetKey === 'parentid_name2') {
      const hit = supplierSubcategoryList(state.config?.selected_supplier, false)
        .find(mapping => mapping.subcategory && normalizeForCompare(mapping.source) === normalized);
      if (hit) return hit.subcategory;
      return getAllTreeSubcategories().find(sub => normalizeForCompare(sub) === normalized) || source;
    }
    const category = getCategoryTree().find(item => normalizeForCompare(item.category) === normalized);
    return category ? category.category : source;
  }

  function getRawFilterValue(row, targetKey) {
    const index = getFilterSourceIndex(targetKey);
    if (index < 0 || index >= row.length) return '';
    const value = String(row[index] ?? '');
    return targetKey === 'parentid_name1' || targetKey === 'parentid_name2' ? mapConfiguredValue(value, targetKey) : value;
  }

  function getRawCategoryValue(row) {
    return getRawFilterValue(row, 'parentid_name1');
  }

  function getSourceRowNumber(previewIndex) {
    const source = state.inspect?.source;
    const value = source?.preview_row_numbers?.[previewIndex];
    if (Number.isInteger(value) && value > 0) return value;
    return (Number(source?.header_row) || getHeaderRow()) + previewIndex + 1;
  }

  function getEffectiveCategoryValue(row, rowNumber) {
    const key = String(rowNumber);
    if (Object.prototype.hasOwnProperty.call(state.categoryOverrides, key)) {
      return String(state.categoryOverrides[key] ?? '');
    }
    const templateItem = getTemplateItemForRow(row);
    if (templateItem && templateItem.category) return templateItem.category;
    return getRawCategoryValue(row);
  }

  function getEffectiveSubcategoryValue(row, rowNumber) {
    const key = String(rowNumber);
    if (Object.prototype.hasOwnProperty.call(state.subcategoryOverrides, key)) {
      return String(state.subcategoryOverrides[key] ?? '');
    }
    const templateItem = getTemplateItemForRow(row);
    if (templateItem && templateItem.subcategory) return templateItem.subcategory;
    return getMappedRowValue(row, 'parentid_name2');
  }

  function getPreviewColumnValue(row, rowNumber, targetKey) {
    if (targetKey === 'parentid_name1') return getEffectiveCategoryValue(row, rowNumber);
    if (targetKey === 'parentid_name2') return getEffectiveSubcategoryValue(row, rowNumber);
    if (targetKey === MINIMUM_QUANTITY_COLUMN_KEY) return getMinimumQuantityValue(row, rowNumber);
    if (targetKey === SUPPLIER_LEAD_TIME_COLUMN_KEY) return getSupplierLeadTimePreview();
    if (targetKey === SUPPLIER_DELIVERY_COLUMN_KEY) return getSupplierDeliveryPreview();
    if (targetKey === 'prop_weight_gross') return appendSupplierWeightUnitPreview(getMappedRowValue(row, targetKey));
    if (DIMENSION_COLUMN_KEYS.includes(targetKey)) return appendSupplierDimensionUnitPreview(getMappedRowValue(row, targetKey));
    if (targetKey === 'price') return supplierRetailPreview(row, rowNumber);
    if (targetKey === MARKUP_COLUMN_KEY) return supplierMarkupPreview(row);
    return getMappedRowValue(row, targetKey);
  }

  // Identifiers and the category fields are never overridden: they are used to find the template item.
  const TEMPLATE_OVERRIDE_EXCLUDED_KEYS = new Set(['barcode', 'vendor_code', 'name', 'parentid_name1', 'parentid_name2']);
  const templateValuesCache = new Map();

  function parseTemplateValues(raw) {
    if (!raw) return {};
    if (!templateValuesCache.has(raw)) {
      let parsed = {};
      try { parsed = JSON.parse(raw) || {}; } catch (err) { parsed = {}; }
      templateValuesCache.set(raw, parsed);
    }
    return templateValuesCache.get(raw);
  }

  function getTemplateOverrideValue(row, targetKey) {
    if (TEMPLATE_OVERRIDE_EXCLUDED_KEYS.has(targetKey)) return null;
    if (!state.templateItems.length) return null;
    const item = getTemplateItemForRow(row);
    if (!item || !item.values) return null;
    const values = parseTemplateValues(item.values);
    if (!Object.prototype.hasOwnProperty.call(values, targetKey)) return null;
    const value = String(values[targetKey] ?? '').trim();
    return value === '' ? null : value;
  }

  function getMappedRowValue(row, targetKey) {
    const overridden = getTemplateOverrideValue(row, targetKey);
    if (overridden !== null) return overridden;
    if (Object.prototype.hasOwnProperty.call(state.compositeMapping, targetKey)) {
      return state.compositeMapping[targetKey]
        .map((index) => String(row[index] ?? '').trim())
        .filter(Boolean)
        .join('\n');
    }
    const sourceIndex = state.mapping[targetKey];
    if (sourceIndex === undefined || sourceIndex === null || sourceIndex < 0 || sourceIndex >= row.length) return '';
    const value = String(row[sourceIndex] ?? '');
    return targetKey === 'parentid_name1' || targetKey === 'parentid_name2' ? mapConfiguredValue(value, targetKey) : value;
  }

  function getSupplierExportRules() {
    const selected = String(state.config?.selected_supplier || '').trim();
    const rulesBySupplier = state.config?.supplier_settings || {};
    if (rulesBySupplier[selected]) return rulesBySupplier[selected];
    const key = Object.keys(rulesBySupplier).find((name) => name.trim().toLowerCase() === selected.toLowerCase());
    return key ? rulesBySupplier[key] : {};
  }

  function getSupplierLeadTimePreview() {
    const rules = getSupplierExportRules();
    if (rules.lead_time_mode === 'days') {
      const days = String(rules.lead_time_days || '').trim();
      return /^\d+$/.test(days) ? days : '';
    }
    if (rules.lead_time_mode !== 'weekday') return '';
    const weekdays = {
      sunday: 0, 'воскресенье': 0, 'воскресенья': 0, monday: 1, 'понедельник': 1, 'понедельника': 1,
      tuesday: 2, 'вторник': 2, 'вторника': 2, wednesday: 3, 'среда': 3, 'среду': 3,
      thursday: 4, 'четверг': 4, 'четверга': 4, friday: 5, 'пятница': 5, 'пятницу': 5,
      saturday: 6, 'суббота': 6, 'субботу': 6,
    };
    const targetDay = weekdays[String(rules.lead_time_weekday || '').trim().toLowerCase()];
    if (targetDay === undefined) return '';
    const date = new Date();
    date.setDate(date.getDate() + ((targetDay - date.getDay() + 7) % 7));
    const day = String(date.getDate()).padStart(2, '0');
    const month = String(date.getMonth() + 1).padStart(2, '0');
    return `${day}.${month}.${date.getFullYear()}`;
  }

  function getSupplierDeliveryPreview() {
    const rules = getSupplierExportRules();
    switch (rules.delivery_mode) {
      case 'free': return 'Бесплатно';
      case 'free_from': {
        const amount = String(rules.free_delivery_from || '').trim();
        return amount && /^\d+(?:[.,]\d+)?$/.test(amount.replace(/\s+/g, ''))
          ? `Бесплатно от ${amount} руб.` : '';
      }
      case 'paid': {
        const amount = String(rules.delivery_cost || '').trim();
        return amount && /^\d+(?:[.,]\d+)?$/.test(amount.replace(/\s+/g, ''))
          ? `Стоимость доставки ${amount} руб.` : '';
      }
      case 'manager': return 'Стоимость доставки уточняйте у менеджера';
      default: return '';
    }
  }

  function appendSupplierWeightUnitPreview(value) {
    const original = String(value ?? '').trim();
    const unit = String(getSupplierExportRules().weight_unit || '').trim().toLowerCase();
    const suffix = unit === 'g' ? 'Гр.' : (unit === 'kg' ? 'Кг.' : '');
    if (!suffix || !original) return original;
    const numeric = original.replace(/\s*(?:килограммов|килограмма|килограмм|kilograms?|граммов|грамма|грамм|grams?|кг\.?|гр\.?|г\.?|kg|g)$/i, '').trim();
    return /^[+-]?\d+(?:[.,]\d+)?$/.test(numeric) ? `${numeric} ${suffix}` : original;
  }

  function parsePriceNumber(value) {
    const cleaned = String(value ?? '').replace(/[\s\u00a0]/g, '').replace(',', '.');
    return /^\d+(?:\.\d+)?$/.test(cleaned) ? Number(cleaned) : NaN;
  }

  // Same rule as the export: kopecks, comma kept when the source price used a comma.
  function formatPriceValue(value, sample) {
    const text = String(Math.round(value * 100) / 100);
    return String(sample ?? '').includes(',') ? text.replace('.', ',') : text;
  }

  // Retail price as the export will write it: wholesale plus markup (default source),
  // then never below the recommended retail price.
  function supplierRetailPreview(row, rowNumber) {
    const retailRaw = getMappedRowValue(row, 'price').trim();
    const wholesaleRaw = getMappedRowValue(row, 'price_wholesale').trim();
    const recommendedRaw = getMappedRowValue(row, 'price_recommended').trim();
    const rules = getSupplierExportRules();
    let retail = retailRaw;
    if ((rules.markup_mode || 'wholesale') !== 'retail') {
      const base = parsePriceNumber(wholesaleRaw);
      const percent = parsePriceNumber(rules.markup_percent);
      if (!Number.isNaN(base) && !Number.isNaN(percent)) {
        retail = formatPriceValue(base * (1 + percent / 100), wholesaleRaw);
      }
    }
    const floor = parsePriceNumber(recommendedRaw);
    const value = parsePriceNumber(retail);
    if (!Number.isNaN(floor) && !Number.isNaN(value) && value < floor) return recommendedRaw;
    return retail;
  }

  // The markup in effect: the typed percent in wholesale mode, otherwise the percent
  // worked out from this row's wholesale and retail prices.
  function supplierMarkupPreview(row) {
    const rules = getSupplierExportRules();
    const typed = String(rules.markup_percent || '').trim();
    if ((rules.markup_mode || 'wholesale') === 'wholesale' && typed) return `${typed}%`;
    const retail = parsePriceNumber(getMappedRowValue(row, 'price'));
    const wholesale = parsePriceNumber(getMappedRowValue(row, 'price_wholesale'));
    if (!(retail > 0) || !(wholesale > 0)) return '';
    const percent = Math.round((retail / wholesale - 1) * 100);
    return percent >= 0 ? `${percent}%` : '';
  }

  // Shows the supplier's dimension unit after length, width and height, as the export does.
  function appendSupplierDimensionUnitPreview(value) {
    const original = String(value ?? '').trim();
    const unit = String(getSupplierExportRules().dimension_unit || '').trim().toLowerCase();
    const suffix = unit === 'mm' ? 'мм.' : (unit === 'cm' ? 'см.' : (unit === 'meter' ? 'метра' : ''));
    if (!suffix || !original) return original;
    const numeric = original.replace(/\s*(?:миллиметров|миллиметра|миллиметр|сантиметров|сантиметра|сантиметр|метров|метра|метр|мм\.?|см\.?|м\.?|mm|cm|m)$/i, '').trim();
    return /^[+-]?\d+(?:[.,]\d+)?$/.test(numeric) ? `${numeric} ${suffix}` : original;
  }

  function getMinimumQuantityValue(row, rowNumber) {
    const key = String(rowNumber);
    return Object.prototype.hasOwnProperty.call(state.minimumQuantityOverrides, key)
      ? String(state.minimumQuantityOverrides[key] ?? '')
      : getMappedRowValue(row, MINIMUM_QUANTITY_COLUMN_KEY);
  }

  function getUniqueFilterValues(targetKey) {
    const seen = new Set();
    const values = [];
    (state.inspect?.source?.preview_rows || []).forEach((row, previewIndex) => {
      const rowNumber = getSourceRowNumber(previewIndex);
      const value = getPreviewColumnValue(row, rowNumber, targetKey).trim();
      if (!value || seen.has(value)) return;
      seen.add(value);
      values.push(value);
    });
    return values.sort((a, b) => a.localeCompare(b, 'ru', { sensitivity: 'base' }));
  }

  // ---------- Column filter panel (Excel-like): sort, search, checkbox list with counts ----------
  let columnFilterEl = null;
  let columnFilterState = null; // { key, title, values: [{ value, label, count }], selected: Set, search }

  function normalizeFilterSelection(value) {
    if (Array.isArray(value)) return value.length ? value.map(item => String(item)) : null;
    const text = String(value ?? '').trim();
    return text ? [text] : null;
  }

  function hasColumnFilter(key) {
    return normalizeFilterSelection(state.columnFilters?.[key]) !== null;
  }

  // In template mode the value lists cover only the rows that belong to the template.
  function getColumnValueCounts(key) {
    const counts = new Map();
    const templateOnly = shouldFilterByTemplate();
    (state.inspect?.source?.preview_rows || []).forEach((row, previewIndex) => {
      if (templateOnly && !getTemplateItemForRow(row)) return;
      const value = getPreviewColumnValue(row, getSourceRowNumber(previewIndex), key).trim();
      counts.set(value, (counts.get(value) || 0) + 1);
    });
    return counts;
  }

  function closeColumnFilterPanel() {
    if (columnFilterEl) columnFilterEl.remove();
    columnFilterEl = null;
    columnFilterState = null;
  }

  function placeColumnFilterPanel(anchor) {
    if (!columnFilterEl || !anchor) return;
    const rect = anchor.getBoundingClientRect();
    const width = 340;
    const height = columnFilterEl.offsetHeight || 420;
    let top = rect.bottom + 4;
    if (top + height > window.innerHeight - 8) top = Math.max(8, rect.top - height - 4);
    columnFilterEl.style.top = `${top}px`;
    columnFilterEl.style.left = `${Math.max(8, Math.min(rect.left, window.innerWidth - width - 8))}px`;
    columnFilterEl.style.width = `${width}px`;
  }

  function openColumnFilterPanel(anchor, key) {
    if (!state.inspect) {
      showToast('Сначала загрузите файл', 'error');
      return;
    }
    if (columnFilterEl && columnFilterState?.key === key) {
      closeColumnFilterPanel();
      return;
    }
    closeColumnFilterPanel();
    const target = getTargetColumnsForTable().find(column => column.key === key);
    const title = target?.name || key;
    const values = [...getColumnValueCounts(key).entries()]
      .sort(([a], [b]) => {
        if (a === '') return 1;
        if (b === '') return -1;
        return a.localeCompare(b, 'ru', { numeric: true, sensitivity: 'base' });
      })
      .map(([value, count]) => ({ value, label: value || '(пусто)', count }));
    const current = normalizeFilterSelection(state.columnFilters?.[key]);
    columnFilterState = {
      key,
      title,
      values,
      selected: new Set(current ? current : values.map(item => item.value)),
      search: '',
    };
    columnFilterEl = document.createElement('div');
    columnFilterEl.className = 'column-filter-panel';
    columnFilterEl.setAttribute('role', 'dialog');
    columnFilterEl.setAttribute('aria-label', 'Фильтр столбца ' + title);
    document.body.appendChild(columnFilterEl);
    columnFilterEl.addEventListener('click', onColumnFilterClick);
    columnFilterEl.addEventListener('change', onColumnFilterChange);
    columnFilterEl.addEventListener('input', onColumnFilterInput);
    renderColumnFilterPanel(anchor);
  }

  function visibleColumnFilterValues() {
    const query = columnFilterState.search.trim().toLowerCase();
    return columnFilterState.values.filter(item => !query || item.label.toLowerCase().includes(query));
  }

  function renderColumnFilterPanel(anchor) {
    const st = columnFilterState;
    if (!st || !columnFilterEl) return;
    const visible = visibleColumnFilterValues();
    const allChecked = visible.length > 0 && visible.every(item => st.selected.has(item.value));
    const someChecked = visible.some(item => st.selected.has(item.value));
    const titleText = escapeHtml(st.title);
    const hasFilter = hasColumnFilter(st.key);
    const list = visible.length
      ? visible.map((item, index) => `
        <label class="cf-row">
          <input type="checkbox" data-cf="value" data-cf-index="${index}"${st.selected.has(item.value) ? ' checked' : ''}>
          <span class="cf-val">${escapeHtml(item.label)}</span>
          <span class="cf-count">${item.count}</span>
        </label>`).join('')
      : '<div class="cf-empty">Ничего не найдено</div>';
    columnFilterEl.innerHTML = `
      <div class="cf-head"><span class="cf-title">${titleText}</span><button type="button" class="cf-close" data-cf="close" aria-label="Закрыть">×</button></div>
      <button type="button" class="cf-action" data-cf="sort-asc"><span class="cf-badge">А↓Я</span>Сортировка от А до Я</button>
      <button type="button" class="cf-action" data-cf="sort-desc"><span class="cf-badge">Я↓А</span>Сортировка от Я до А</button>
      <button type="button" class="cf-action" data-cf="clear"${hasFilter ? '' : ' disabled'}><span class="cf-badge">×</span>Удалить фильтр с «${titleText}»</button>
      <div class="cf-search"><input type="search" data-cf="search" value="${escapeHtml(st.search)}" placeholder="Поиск" aria-label="Поиск значений"></div>
      <label class="cf-row cf-all"><input type="checkbox" data-cf="all"${allChecked ? ' checked' : ''}><span class="cf-val">(Выделить все)</span></label>
      <div class="cf-list">${list}</div>
      <div class="cf-foot">
        <span class="cf-summary">Выбрано: ${st.selected.size} из ${st.values.length}</span>
        <span class="cf-buttons">
          <button type="button" class="btn btn-secondary" data-cf="cancel">Отмена</button>
          <button type="button" class="btn btn-primary" data-cf="ok">OK</button>
        </span>
      </div>`;
    const allBox = columnFilterEl.querySelector('[data-cf="all"]');
    if (allBox) allBox.indeterminate = someChecked && !allChecked;
    placeColumnFilterPanel(anchor || document.querySelector(`#headNamesRow [data-action="column-filter"][data-filter-key="${CSS.escape(st.key)}"]`));
  }

  function applyColumnFilterSelection() {
    const st = columnFilterState;
    if (!st) return;
    if (st.selected.size === 0) {
      showToast('Выберите хотя бы одно значение', 'error');
      return;
    }
    if (!state.columnFilters || typeof state.columnFilters !== 'object') state.columnFilters = {};
    if (st.selected.size === st.values.length) {
      delete state.columnFilters[st.key];
    } else {
      state.columnFilters[st.key] = st.values.filter(item => st.selected.has(item.value)).map(item => item.value);
    }
    closeColumnFilterPanel();
    const tableWrap = $('dataTableWrap');
    if (tableWrap) tableWrap.scrollTop = 0;
    renderDataTable();
  }

  function onColumnFilterClick(event) {
    const button = event.target.closest('[data-cf]');
    if (!button || !columnFilterState) return;
    const action = button.dataset.cf;
    const key = columnFilterState.key;
    if (action === 'close' || action === 'cancel') {
      closeColumnFilterPanel();
    } else if (action === 'ok') {
      applyColumnFilterSelection();
    } else if (action === 'sort-asc' || action === 'sort-desc') {
      state.columnSort = { key, dir: action === 'sort-desc' ? 'desc' : 'asc' };
      closeColumnFilterPanel();
      renderDataTable();
    } else if (action === 'clear' && !button.disabled) {
      delete state.columnFilters[key];
      closeColumnFilterPanel();
      renderDataTable();
    }
  }

  function onColumnFilterChange(event) {
    const st = columnFilterState;
    if (!st) return;
    const input = event.target;
    if (input.dataset.cf === 'value') {
      const item = visibleColumnFilterValues()[Number(input.dataset.cfIndex)];
      if (!item) return;
      if (input.checked) st.selected.add(item.value);
      else st.selected.delete(item.value);
    } else if (input.dataset.cf === 'all') {
      visibleColumnFilterValues().forEach(item => {
        if (input.checked) st.selected.add(item.value);
        else st.selected.delete(item.value);
      });
    } else {
      return;
    }
    renderColumnFilterPanel();
  }

  function onColumnFilterInput(event) {
    const st = columnFilterState;
    if (!st || event.target.dataset.cf !== 'search') return;
    st.search = event.target.value;
    renderColumnFilterPanel();
    const search = columnFilterEl?.querySelector('[data-cf="search"]');
    if (search) {
      search.focus();
      search.setSelectionRange(search.value.length, search.value.length);
    }
  }

  function initColumnFilterPanel() {
    document.addEventListener('mousedown', (event) => {
      if (!columnFilterEl) return;
      if (columnFilterEl.contains(event.target) || event.target.closest?.('[data-action="column-filter"]')) return;
      closeColumnFilterPanel();
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && columnFilterEl) closeColumnFilterPanel();
    });
    window.addEventListener('resize', () => closeColumnFilterPanel());
  }

  // Current source values of the supplier's «Настройка шаблонов» columns for one row, as JSON.
  function collectTemplateValues(row) {
    const keys = Array.isArray(getSupplierExportRules().template_columns) ? getSupplierExportRules().template_columns : [];
    const values = {};
    keys.forEach((key) => {
      if (TEMPLATE_OVERRIDE_EXCLUDED_KEYS.has(key)) return;
      const value = getMappedRowValue(row, key).trim();
      if (value) values[key] = value;
    });
    return Object.keys(values).length ? JSON.stringify(values) : '';
  }

  function getFilteredPreviewRows() {
    if (!state.inspect) return [];
    const rows = state.inspect.source.preview_rows || [];
    const categoryFilter = (state.categoryFilter || '').trim();
    const importerFilter = (state.importerFilter || '').trim();
    const activeColumnFilters = [];
    Object.entries(state.columnFilters || {}).forEach(([key, selected]) => {
      const values = normalizeFilterSelection(selected);
      if (values) activeColumnFilters.push([key, new Set(values)]);
    });
    const filtered = [];
    for (let previewIndex = 0; previewIndex < rows.length; previewIndex++) {
      const row = rows[previewIndex];
      const rowNumber = getSourceRowNumber(previewIndex);
      if (shouldFilterByTemplate() && !getTemplateItemForRow(row)) continue;
      const category = getEffectiveCategoryValue(row, rowNumber);
      if (categoryFilter && category.trim() !== categoryFilter) continue;
      if (importerFilter && getRawFilterValue(row, 'prop_importer').trim() !== importerFilter) continue;
      let passesColumnFilters = true;
      for (const [key, allowed] of activeColumnFilters) {
        if (!allowed.has(getPreviewColumnValue(row, rowNumber, key).trim())) {
          passesColumnFilters = false;
          break;
        }
      }
      if (!passesColumnFilters) continue;
      if (state.noveltyOnly && getRawFilterValue(row, 'prop_new').trim() !== '1') continue;
      filtered.push({ row, previewIndex, rowNumber, category });
    }

    // Without a chosen sort the preview keeps the source file order.
    if (state.columnSort) {
      const { key, dir } = state.columnSort;
      const direction = dir === 'desc' ? -1 : 1;
      filtered.sort((a, b) => direction * getPreviewColumnValue(a.row, a.rowNumber, key).trim()
        .localeCompare(getPreviewColumnValue(b.row, b.rowNumber, key).trim(), 'ru', { numeric: true, sensitivity: 'base' }));
    }
    return filtered;
  }

  // ---------- Shared column-value popover ----------
  function positionCategoryPopover(anchorEl) {
    const pop = document.getElementById('categoryPopover');
    if (!pop) return;
    const anchor = anchorEl || document.querySelector('[data-action="column-filter"]');
    const rawRect = anchor ? anchor.getBoundingClientRect() : { left: 8, top: 8, bottom: 8 };
    const rect = {
      left: appCoordinate(rawRect.left),
      top: appCoordinate(rawRect.top),
      bottom: appCoordinate(rawRect.bottom),
    };
    const viewport = appViewport();
    const width = Math.max(1, Math.min(520, viewport.width - 16));
    const left = Math.max(8, Math.min(rect.left, viewport.width - width - 8));
    const maxHeight = Math.max(120, Math.min(360, viewport.height - 16));
    let top = rect.bottom + 2;
    if (top + maxHeight > viewport.height - 8) {
      top = Math.max(8, rect.top - maxHeight - 2);
    }
    const availableHeight = Math.max(120, viewport.height - top - 8);

    pop.style.width = width + 'px';
    pop.style.left = left + 'px';
    pop.style.top = top + 'px';
    pop.style.maxHeight = Math.min(maxHeight, availableHeight) + 'px';
    const prompt = document.getElementById('categoryPrompt');
    const list = document.getElementById('categoryList');
    if (list) {
      const promptHeight = prompt ? prompt.offsetHeight : 0;
      const listHeight = Math.max(100, Math.min(290, availableHeight - promptHeight - 60));
      list.style.height = listHeight + 'px';
      list.style.maxHeight = listHeight + 'px';
    }
  }

  function openCategoryPopover(anchorEl, mode = 'filter', rowInfo = null, filterKey = 'parentid_name1') {
    if (!state.inspect) {
      showToast('Сначала загрузите файл', 'error');
      return;
    }
    const selectedKey = mode === 'row' ? (rowInfo?.fieldKey || 'parentid_name1') : filterKey;
    if (mode === 'row' && getFilterSourceIndex(selectedKey) < 0) {
      const target = getTargetColumnsForTable().find(column => column.key === selectedKey);
      showToast('Сначала сопоставьте исходный столбец «' + (target?.name || selectedKey) + '»', 'error');
      return;
    }

    state.categoryPopoverMode = mode;
      state.categoryPopoverFilterKey = selectedKey;
      state.categoryEditingRow = null;
    state.categorySelected = mode === 'row'
      ? ''
      : String(state.columnFilters?.[selectedKey] || '');
    const prompt = document.getElementById('categoryPrompt');
    if (mode === 'row' && rowInfo) {
      const originalCategory = getPreviewColumnValue(rowInfo.row, rowInfo.rowNumber, selectedKey).trim();
      const currentCategory = originalCategory;
      const productName = getMappedRowValue(rowInfo.row, 'name').trim();
      const article = getMappedRowValue(rowInfo.row, 'vendor_code').trim();
      const itemLabel = [productName, article ? 'Артикул: ' + article : ''].filter(Boolean).join(' · ')
        || ('строка источника ' + rowInfo.rowNumber);
      const originalValue = getMappedRowValue(rowInfo.row, selectedKey).trim();
      state.categoryEditingRow = {
        rowNumber: rowInfo.rowNumber,
        fieldKey: selectedKey,
        row: rowInfo.row,
        originalCategory: originalValue,
        currentValue: currentCategory,
        itemLabel,
      };
      state.categorySelected = currentCategory;
      const fieldLabel = selectedKey === 'parentid_name2' ? 'Подкатегория' : 'Категория';
      if (prompt) {
        prompt.innerHTML = `<div><strong>Номенклатура:</strong> ${escapeHtml(itemLabel)}</div><div><strong>${fieldLabel}:</strong> ${escapeHtml(currentCategory || '(не задана)')}</div><div class="category-prompt-hint">Для возврата выберите исходное значение: ${escapeHtml(originalValue || '(пусто)')}</div>`;
      }
    } else if (prompt) {
      const target = getTargetColumnsForTable().find(column => column.key === selectedKey);
      prompt.textContent = 'Выберите значение столбца «' + (target?.name || selectedKey) + '» для фильтрации списка';
    }

    const pop = document.getElementById('categoryPopover');
    pop.classList.remove('hidden');
    pop.dataset.open = '1';
    positionCategoryPopover(anchorEl);
    renderCategoryList();
    void loadCategoryOptions();
  }

  function closeCategoryPopover() {
    const pop = document.getElementById('categoryPopover');
    if (pop) {
      pop.classList.add('hidden');
      pop.dataset.open = '0';
    }
    state.categoryEditingRow = null;
  }

  async function loadCategoryOptions() {
    const columnIndex = getFilterSourceIndex(state.categoryPopoverFilterKey);
    if (state.categoryPopoverMode === 'filter' && shouldFilterByTemplate()) {
      // Template mode: the list is built from the template rows in renderCategoryList, no server request.
      state.categoryOptionsKey = '';
      state.categoryOptions = [];
      state.categoryOptionsLoading = false;
      renderCategoryList();
      return;
    }
    const key = getCategoryOptionsKey();
    if (state.categoryOptionsKey === key) return;

    state.categoryOptionsKey = key;
    state.categoryOptions = [];
    if (columnIndex < 0 || !state.sourceToken) {
      state.categoryOptionsLoading = false;
      renderCategoryList();
      return;
    }

    const requestId = ++state.categoryRequest;
    state.categoryOptionsLoading = true;
    renderCategoryList();

    const query = new URLSearchParams({
      source_token: state.sourceToken,
      column_index: String(columnIndex),
      header_row: String(getHeaderRow()),
      sheet_name: getSelectedSheet(),
    });
    try {
      const result = await api('/api/categories?' + query.toString());
      if (requestId !== state.categoryRequest || key !== getCategoryOptionsKey()) return;
      const categories = Array.isArray(result.categories) ? result.categories : [];
      state.categoryOptions = Array.from(new Set(categories.map(value => mapConfiguredValue(value, state.categoryPopoverFilterKey))));
      state.categoryOptionsLoading = false;
    } catch (err) {
      if (requestId !== state.categoryRequest || key !== getCategoryOptionsKey()) return;
      state.categoryOptionsKey = '';
      state.categoryOptionsLoading = false;
      showToast(err.message, 'error');
    }
    renderCategoryList();
  }

  function renderCategoryList() {
    const list = document.getElementById('categoryList');
    const count = document.getElementById('categoryCount');
    const okButton = document.getElementById('categoryOkBtn');
    if (!list) return;

    if (state.categoryOptionsLoading && state.categoryOptionsKey === getCategoryOptionsKey()) {
      list.innerHTML = '<option value="" disabled selected>Загрузка вариантов…</option>';
      if (count) count.textContent = 'Вариантов: …';
      if (okButton) okButton.disabled = true;
      return;
    }
    if (okButton) okButton.disabled = false;

    const editingRow = state.categoryEditingRow;
    const filterKey = state.categoryPopoverFilterKey;
    // In template filter mode the list holds only the values of the filtered template rows.
    const templateFilterMode = state.categoryPopoverMode === 'filter' && shouldFilterByTemplate();
    let values = templateFilterMode
      ? [...getColumnValueCounts(filterKey).keys()].filter(value => value !== '')
      : (state.categoryOptionsKey === getCategoryOptionsKey()
        ? state.categoryOptions.slice()
        : getUniqueFilterValues(filterKey));
    if (templateFilterMode) {
      values.sort((a, b) => a.localeCompare(b, 'ru', { numeric: true, sensitivity: 'base' }));
    } else if (filterKey === 'parentid_name1' || filterKey === 'parentid_name2') {
      const valueKey = filterKey === 'parentid_name1' ? 'category' : 'subcategory';
      const extraValues = state.templateItems.map(item => mapConfiguredValue(item[valueKey], filterKey));
      if (filterKey === 'parentid_name1') {
        extraValues.push(...getCategoryTree().map(item => item.category));
      } else {
        extraValues.push(...getAllTreeSubcategories());
      }
      const seen = new Set(values.map(value => normalizeForCompare(value)));
      extraValues.forEach(value => {
        const text = String(value || '').trim();
        const normalized = normalizeForCompare(text);
        if (normalized && !seen.has(normalized)) {
          seen.add(normalized);
          values.push(text);
        }
      });
      values.sort((a, b) => a.localeCompare(b, 'ru', { sensitivity: 'base' }));
    }
    if (state.categoryPopoverMode === 'row' && editingRow?.fieldKey === 'parentid_name2') {
      const assigned = getSupplierSubcategories(getEffectiveCategoryValue(editingRow.row, editingRow.rowNumber));
      if (assigned.length) {
        const preserveValues = [editingRow.originalCategory, editingRow.currentValue]
          .map(value => String(value || '').trim())
          .filter(Boolean);
        values = assigned.slice();
        preserveValues.forEach(value => {
          if (!values.some(candidate => normalizeForCompare(candidate) === normalizeForCompare(value))) values.push(value);
        });
      }
    }
    if (count) count.textContent = 'Вариантов: ' + values.length;

    const allowEmptyCategory = state.categoryPopoverMode === 'row' && editingRow?.originalCategory === '';
    const showAllCategories = state.categoryPopoverMode === 'filter';
    if (values.length === 0 && !allowEmptyCategory && !showAllCategories) {
      list.innerHTML = '<option value="" disabled selected>Значения не найдены</option>';
      state.categorySelected = '';
      return;
    }

    const allCategoriesOption = showAllCategories ? '<option value="">Все значения</option>' : '';
    const emptyOption = allowEmptyCategory ? '<option value="">(без категории — оставить пустой)</option>' : '';
    list.innerHTML = allCategoriesOption + emptyOption + values.map((value) => `<option value="${escapeHtml(value)}">${escapeHtml(value)}</option>`).join('');
    const selected = values.includes(state.categorySelected) ? state.categorySelected : '';
    list.value = selected;
    state.categorySelected = selected;
  }

  function selectCategoryForFilter(value) {
    state.categorySelected = value || '';
  }

  function applyCategoryOk() {
    const selected = (state.categorySelected || '').trim();
    if (state.categoryPopoverMode === 'row') {
      const editingRow = state.categoryEditingRow;
      if (!editingRow) return;
      if (!selected && editingRow.originalCategory !== '') {
        showToast('Выберите значение из списка', 'error');
        return;
      }
      const key = String(editingRow.rowNumber);
      const fieldKey = editingRow.fieldKey || 'parentid_name1';
      const overrides = fieldKey === 'parentid_name2' ? state.subcategoryOverrides : state.categoryOverrides;
      const templateItem = getTemplateItemForRow(editingRow.row);
      const templateValue = fieldKey === 'parentid_name2' ? templateItem?.subcategory : templateItem?.category;
      const sourceValue = getMappedRowValue(editingRow.row, fieldKey).trim();
      const defaultValue = String(templateValue || sourceValue).trim();
      const categoryChanged = fieldKey === 'parentid_name1' && selected !== String(editingRow.currentValue || '').trim();
      if (selected === defaultValue) delete overrides[key];
      else overrides[key] = selected;
      if (categoryChanged) delete state.subcategoryOverrides[key];
      const assignedSubcategories = fieldKey === 'parentid_name1' ? getSupplierSubcategories(selected) : [];
      if (assignedSubcategories.length === 1) state.subcategoryOverrides[key] = assignedSubcategories[0];
      closeCategoryPopover();
      renderDataTable();
      if (fieldKey === 'parentid_name1' && assignedSubcategories.length > 1) {
        const subcategoryButton = $('dataBody')?.querySelector(`[data-action="subcategory-edit"][data-source-row="${CSS.escape(key)}"]`);
        if (subcategoryButton) openCategoryPopover(subcategoryButton, 'row', {
          row: editingRow.row,
          rowNumber: editingRow.rowNumber,
          fieldKey: 'parentid_name2',
        }, 'parentid_name2');
        showToast('Выберите подкатегорию, назначенную этой категории', 'success');
      } else {
        showToast(selected === editingRow.originalCategory
          ? 'Для номенклатуры восстановлено исходное значение'
          : (fieldKey === 'parentid_name2' ? 'Подкатегория изменена для товара' : 'Категория изменена для товара'), 'success');
      }
      return;
    }

    if (!state.columnFilters || typeof state.columnFilters !== 'object') state.columnFilters = {};
    if (selected) state.columnFilters[state.categoryPopoverFilterKey] = selected;
    else delete state.columnFilters[state.categoryPopoverFilterKey];
    const tableWrap = $('dataTableWrap');
    if (tableWrap) tableWrap.scrollTop = 0;
    closeCategoryPopover();
    renderDataTable();
  }

  function initCategoryPopover() {
    const okButton = document.getElementById('categoryOkBtn');
    const list = document.getElementById('categoryList');
    if (okButton) okButton.addEventListener('click', applyCategoryOk);
    if (list) {
      list.addEventListener('change', () => selectCategoryForFilter(list.value));
      list.addEventListener('dblclick', () => {
        selectCategoryForFilter(list.value);
        applyCategoryOk();
      });
    }

    document.addEventListener('mousedown', (event) => {
      const pop = document.getElementById('categoryPopover');
      if (!pop || pop.dataset.open !== '1' || pop.contains(event.target)) return;
      const target = event.target.closest && (
        event.target.closest('[data-action="column-filter"]') ||
        event.target.closest('[data-action="category-edit"], [data-action="subcategory-edit"]') ||
        event.target.closest('#headNamesRow th[data-col-key="parentid_name1"]') ||
        event.target.closest('#headNamesRow th[data-col-key="prop_importer"]') ||
        event.target.closest('#headNamesRow th[data-col-key="prop_new"]')
      );
      if (!target) closeCategoryPopover();
    });

    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && document.getElementById('categoryPopover')?.dataset.open === '1') {
        closeCategoryPopover();
        event.stopPropagation();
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
      state.tableRows = [];
      state.tableColumns = [];
      state.renderedTableRange = null;
      headNumbers.innerHTML = '';
      headNames.innerHTML = '';
      tbody.innerHTML = '<tr class="empty-row"><td class="empty-cell"><div class="empty-state"><div class="empty-title">Нет настроенных столбцов</div><div class="empty-text">Добавьте столбцы во вкладке «Настройка столбцов».</div></div></td></tr>';
      return;
    }

    // Header row 1: numbers
    let hn = `<th class="row-num-head" data-col-key="${ROW_NUMBER_COLUMN_KEY}">№<span class="col-resizer" data-resize-col="${ROW_NUMBER_COLUMN_KEY}" title="Изменить ширину столбца"></span></th>`;
    targets.forEach((col, i) => {
      hn += `<th style="width:${getColWidth(col.key)}px" data-col-key="${escapeHtml(col.key)}"><div class="th-inner">${i + 1}</div><span class="col-resizer" data-resize-col="${escapeHtml(col.key)}"></span></th>`;
    });
    headNumbers.innerHTML = hn;

    // Header row 2: names
    let hname = `<th class="row-num-head" data-col-key="${ROW_NUMBER_COLUMN_KEY}">Позиция<span class="col-resizer" data-resize-col="${ROW_NUMBER_COLUMN_KEY}" title="Изменить ширину столбца"></span></th>`;
    targets.forEach((col) => {
      const title = col.name || col.key;
      const isNovelty = col.key === 'prop_new';
      const isName = col.key === 'name';
      const toggleActive = isName ? state.templatePreview : state.noveltyOnly;
      const filterActive = (hasColumnFilter(col.key) || state.columnSort?.key === col.key) ? ' active' : '';
      const filterBtn = `<button type="button" class="th-filter-btn${filterActive}" data-action="column-filter" data-filter-key="${escapeHtml(col.key)}" title="Фильтр: ${escapeHtml(title)}" aria-label="Фильтр ${escapeHtml(title)}">▾</button>`;
      // The header itself is the toggle (click); no letter indicator is drawn.
      const toggleBtn = '';
      const toggleHeaderClass = isName ? ' template-name-filter-header' : (isNovelty ? ' novelty-toggle-header' : '');
      const toggleActiveClass = toggleActive
        ? (isName ? ' template-name-filter-active' : (isNovelty ? ' novelty-toggle-active' : ''))
        : '';
      const headerTitle = isName
        ? (toggleActive ? 'Показаны товары из шаблона; нажмите заголовок для переключения' : 'Нажмите заголовок, чтобы показать только товары из шаблона')
        : (isNovelty
          ? (toggleActive ? 'Показаны только новинки; нажмите заголовок для переключения' : 'Нажмите заголовок, чтобы показать только новинки')
          : title);
      hname += `<th class="${toggleHeaderClass}${toggleActiveClass}" data-col-key="${escapeHtml(col.key)}" title="${escapeHtml(headerTitle)}"><div class="th-inner th-inner-flex"><span class="th-title">${escapeHtml(title)}</span><span class="th-header-controls">${toggleBtn}${filterBtn}</span></div><span class="col-resizer" data-resize-col="${escapeHtml(col.key)}"></span></th>`;
    });
    headNames.innerHTML = hname;

    // Wire resizers
    wireColumnResizers($('dataTable'));
    applyColumnWidth(ROW_NUMBER_COLUMN_KEY, getColWidth(ROW_NUMBER_COLUMN_KEY));

    // Every source column has its own distinct-value filter.
    headNames.querySelectorAll('[data-action="column-filter"]').forEach((button) => {
      button.addEventListener('click', (event) => {
        event.preventDefault();
        event.stopPropagation();
        openColumnFilterPanel(button, button.dataset.filterKey);
      });
    });

    const nameHeader = headNames.querySelector('th[data-col-key="name"]');
    if (nameHeader) {
      nameHeader.style.cursor = 'pointer';
      nameHeader.setAttribute('aria-pressed', String(state.templatePreview));
      nameHeader.addEventListener('click', (event) => {
        if (event.target.closest('.col-resizer, [data-action="column-filter"]')) return;
        if (state.templateItems.length === 0) return;
        event.preventDefault();
        event.stopPropagation();
        state.templatePreview = !state.templatePreview;
        const tableWrap = $('dataTableWrap');
        if (tableWrap) tableWrap.scrollTop = 0;
        updateTemplateToolbar();
        renderDataTable();
      });
    }

    const noveltyHeader = headNames.querySelector('th[data-col-key="prop_new"]');
    if (noveltyHeader) {
      noveltyHeader.style.cursor = 'pointer';
      noveltyHeader.setAttribute('aria-pressed', String(state.noveltyOnly));
      noveltyHeader.addEventListener('click', (event) => {
        if (event.target.closest('.col-resizer, [data-action="column-filter"]')) return;
        event.preventDefault();
        event.stopPropagation();
        state.noveltyOnly = !state.noveltyOnly;
        const tableWrap = $('dataTableWrap');
        if (tableWrap) tableWrap.scrollTop = 0;
        renderDataTable();
      });
    }

    // Body
    state.tableColumns = targets;
    state.renderedTableRange = null;
    if (!state.inspect) {
      resetQueuedTableImagePreloads();
      state.tableRows = [];
      tbody.innerHTML = `<tr class="empty-row"><td colspan="${targets.length + 1}" class="empty-cell"><div class="empty-state"><div class="empty-title">Нет данных</div><div class="empty-text">Нажмите «Загрузить» и выберите .xlsx файл. Столбцы разложатся автоматически по правилам.</div></div></td></tr>`;
      updateStatusBar();
      return;
    }

    resetQueuedTableImagePreloads();
    const allRows = state.inspect.source.preview_rows || [];
    state.tableRows = getFilteredPreviewRows();
    if (state.tableRows.length === 0) {
      let msg;
      if (allRows.length === 0) {
        msg = { title: 'Файл загружен, но строк данных нет', text: 'Проверьте номер строки заголовков и выбранный лист.' };
      } else if (state.categoryFilter || state.importerFilter) {
        msg = { title: 'Нет строк по выбранным фильтрам', text: 'Измените категорию или импортёра либо снимите соответствующий фильтр в заголовке столбца.' };
      } else if (shouldFilterByTemplate() && state.noveltyOnly) {
        msg = { title: 'Нет новинок в шаблоне', text: 'Нажмите заголовок «Новинка» или «Наименование», чтобы снять фильтр.' };
      } else if (shouldFilterByTemplate()) {
        const hasIdentifierMapping = ['barcode', 'vendor_code', 'name'].some(key => Number.isInteger(state.mapping[key]) && state.mapping[key] >= 0);
        msg = !hasIdentifierMapping
          ? { title: 'Не сопоставлен идентификатор товара', text: 'Укажите штрихкод, артикул или наименование, чтобы применить шаблон.' }
          : { title: 'Нет совпадений с шаблоном', text: 'По штрихкоду, артикулу или наименованию товары из текущего шаблона не найдены.' };
      } else if (state.noveltyOnly) {
        msg = state.mapping.prop_new === undefined || state.mapping.prop_new < 0
          ? { title: 'Не сопоставлен столбец «Новинка»', text: 'Укажите в сопоставлении столбец «Новинка», чтобы отфильтровать новинки.' }
          : { title: 'Новинок не найдено', text: 'Нажмите заголовок «Новинка», чтобы показать весь товар.' };
      } else {
        msg = { title: 'Нет строк по выбранному фильтру', text: 'Выберите другую категорию или нажмите «Ок» без выбора, чтобы снять фильтр.' };
      }
      tbody.innerHTML = `<tr class="empty-row"><td colspan="${targets.length + 1}" class="empty-cell"><div class="empty-state"><div class="empty-title">${msg.title}</div><div class="empty-text">${msg.text}</div></div></td></tr>`;
      updateStatusBar();
      return;
    }

    renderVisibleTableRows(true);
    preloadUpcomingTableImages();
    applyAllColumnWidths();
    syncHeaderStickyTops();
    updateStatusBar();
  }

  function renderVisibleTableRows(force = false) {
    const tbody = $('dataBody');
    const wrap = $('dataTableWrap');
    const rows = state.tableRows;
    if (!tbody || !rows || rows.length === 0) return;

    const headerHeight = $('dataHead')?.offsetHeight || 0;
    const viewportHeight = wrap && wrap.clientHeight > 0 ? wrap.clientHeight : 600;
    let scrollTop = wrap ? wrap.scrollTop : 0;
    const maxScrollTop = Math.max(0, headerHeight + rows.length * TABLE_ROW_HEIGHT - viewportHeight);
    if (wrap && scrollTop > maxScrollTop) {
      wrap.scrollTop = maxScrollTop;
      scrollTop = wrap.scrollTop;
    }
    const bodyScrollTop = Math.max(0, scrollTop - headerHeight);
    const firstVisible = Math.floor(bodyScrollTop / TABLE_ROW_HEIGHT);
    const lastVisibleExclusive = Math.ceil(Math.max(0, scrollTop + viewportHeight - headerHeight) / TABLE_ROW_HEIGHT);
    const start = Math.max(0, firstVisible - TABLE_OVERSCAN_ROWS);
    const end = Math.min(rows.length, Math.max(start + 1, lastVisibleExclusive + TABLE_OVERSCAN_ROWS));
    const previous = state.renderedTableRange;
    if (!force && previous && previous.start === start && previous.end === end && previous.count === rows.length) return;
    state.renderedTableRange = { start, end, count: rows.length };

    const targets = state.tableColumns || getTargetColumnsForTable();
    const colspan = targets.length + 1;
    const topSpacerHeight = start * TABLE_ROW_HEIGHT;
    const bottomSpacerHeight = (rows.length - end) * TABLE_ROW_HEIGHT;
    if (force) {
      const html = [];
      if (topSpacerHeight > 0) {
        html.push(`<tr class="virtual-spacer virtual-spacer-top" aria-hidden="true"><td colspan="${colspan}" style="height:${topSpacerHeight}px"></td></tr>`);
      }
      for (let i = start; i < end; i++) html.push(renderDataRow(rows[i], i, targets));
      if (bottomSpacerHeight > 0) {
        html.push(`<tr class="virtual-spacer virtual-spacer-bottom" aria-hidden="true"><td colspan="${colspan}" style="height:${bottomSpacerHeight}px"></td></tr>`);
      }
      tbody.innerHTML = html.join('');
    } else {
      reconcileVisibleTableRows(tbody, rows, start, end, targets, colspan, topSpacerHeight, bottomSpacerHeight);
    }
    observeTableThumbnails(tbody, wrap);
  }

  function reconcileVisibleTableRows(tbody, rows, start, end, targets, colspan, topHeight, bottomHeight) {
    const existingRows = new Map();
    tbody.querySelectorAll('tr.data-row[data-source-row]').forEach((row) => {
      existingRows.set(Number(row.dataset.sourceRow), row);
    });
    const existingTop = tbody.querySelector('tr.virtual-spacer-top');
    const existingBottom = tbody.querySelector('tr.virtual-spacer-bottom');
    const desiredNodes = [];

    if (topHeight > 0) desiredNodes.push(updateVirtualSpacer(existingTop, 'top', topHeight, colspan));
    for (let index = start; index < end; index++) {
      const entry = rows[index];
      let row = existingRows.get(entry.rowNumber);
      if (!row) {
        row = createVisibleDataRow(entry, index, targets);
      } else {
        row.dataset.displayIndex = String(index);
        const rowNumberCell = row.querySelector('.row-num-cell');
        if (rowNumberCell) rowNumberCell.textContent = String(index + 1);
      }
      desiredNodes.push(row);
    }
    if (bottomHeight > 0) desiredNodes.push(updateVirtualSpacer(existingBottom, 'bottom', bottomHeight, colspan));

    const desired = new Set(desiredNodes);
    Array.from(tbody.children).forEach((child) => {
      if (!desired.has(child)) child.remove();
    });
    let cursor = tbody.firstElementChild;
    desiredNodes.forEach((node) => {
      if (node !== cursor) tbody.insertBefore(node, cursor);
      cursor = node.nextElementSibling;
    });
  }

  function updateVirtualSpacer(row, position, height, colspan) {
    if (!row) {
      row = document.createElement('tr');
      row.setAttribute('aria-hidden', 'true');
      row.appendChild(document.createElement('td'));
    }
    row.className = `virtual-spacer virtual-spacer-${position}`;
    const cell = row.firstElementChild;
    cell.colSpan = colspan;
    cell.style.height = height + 'px';
    return row;
  }

  function createVisibleDataRow(entry, displayIndex, targets) {
    const template = document.createElement('template');
    template.innerHTML = renderDataRow(entry, displayIndex, targets);
    return template.content.firstElementChild;
  }

  function getTableThumbnailURL(source) {
    const value = String(source || '').trim();
    if (/^data:image\//i.test(value)) return value;
    return '/api/image-thumbnail?url=' + encodeURIComponent(value);
  }

  function resetQueuedTableImagePreloads() {
    tableImagePreloadQueue.forEach((item) => tableImagePreloadedURLs.delete(item.url));
    tableImagePreloadQueue = [];
    tableImagePreloadQueuedURLs.clear();
    state.tableScrollDirection = 1;
    state.tableLastScrollTop = $('dataTableWrap')?.scrollTop || 0;
  }

  function preloadUpcomingTableImages() {
    const wrap = $('dataTableWrap');
    const rows = state.tableRows;
    if (!wrap || !rows || rows.length === 0) return;
    const headerHeight = $('dataHead')?.offsetHeight || 0;
    const firstVisible = Math.max(0, Math.floor(Math.max(0, wrap.scrollTop - headerHeight) / TABLE_ROW_HEIGHT));
    const rowsToPreload = Math.max(1, Math.ceil((wrap.clientHeight * TABLE_IMAGE_PRELOAD_SCREENS) / TABLE_ROW_HEIGHT));
    const start = state.tableScrollDirection < 0 ? Math.max(0, firstVisible - rowsToPreload) : firstVisible;
    const end = state.tableScrollDirection < 0 ? Math.min(rows.length, firstVisible + 1) : Math.min(rows.length, firstVisible + rowsToPreload);
    const priorityOrder = new Map();

    for (let index = start; index < end; index++) {
      const source = getMappedRowValue(rows[index].row, 'media_img').trim();
      if (!isImageUrl(source)) continue;
      const url = getTableThumbnailURL(source);
      if (!tableImagePreloadedURLs.has(url)) {
        tableImagePreloadedURLs.add(url);
        tableImagePreloadQueuedURLs.add(url);
        tableImagePreloadQueue.push({ url });
      }
      if (tableImagePreloadQueuedURLs.has(url) && !priorityOrder.has(url)) {
        priorityOrder.set(url, priorityOrder.size);
      }
    }

    if (priorityOrder.size > 0) {
      tableImagePreloadQueue.sort((left, right) =>
        (priorityOrder.get(left.url) ?? Number.MAX_SAFE_INTEGER)
        - (priorityOrder.get(right.url) ?? Number.MAX_SAFE_INTEGER));
    }
    pumpTableImagePreloadQueue();
  }

  function pumpTableImagePreloadQueue() {
    while (tableImagePreloadActive < TABLE_IMAGE_PRELOAD_CONCURRENCY && tableImagePreloadQueue.length > 0) {
      const item = tableImagePreloadQueue.shift();
      tableImagePreloadQueuedURLs.delete(item.url);
      tableImagePreloadActive++;
      fetch(item.url, { cache: 'force-cache', priority: 'low' })
        .then((response) => response.ok ? response.blob() : null)
        .catch(() => null)
        .finally(() => {
          tableImagePreloadActive--;
          pumpTableImagePreloadQueue();
        });
    }
  }

  function observeTableThumbnails(tbody, wrap) {
    const images = tbody.querySelectorAll('img[data-thumb-src]');
    if (!images.length) return;
    const startLoading = (image) => {
      if (image.dataset.thumbStarted === '1') return;
      image.dataset.thumbStarted = '1';
      image.src = image.dataset.thumbSrc;
    };
    if (!('IntersectionObserver' in window) || !wrap) {
      images.forEach(startLoading);
      return;
    }
    if (!tableImageObserver) {
      tableImageObserver = new IntersectionObserver((entries) => {
        entries.forEach((entry) => {
          if (!entry.isIntersecting) return;
          startLoading(entry.target);
          tableImageObserver.unobserve(entry.target);
        });
      }, { root: wrap, rootMargin: '480px 0px', threshold: 0.01 });
    }
    images.forEach((image) => tableImageObserver.observe(image));
  }

  function renderDataRow(entry, displayIndex, targets) {
    // Use the filtered display index for numbering; keep previewIndex for source-row edits.
    const { row, rowNumber, previewIndex } = entry;
    let tds = `<td class="row-num-cell">${displayIndex + 1}</td>`;
    const templateSelected = !!getTemplateItemForRow(row);
    targets.forEach((col) => {
      const val = getPreviewColumnValue(row, rowNumber, col.key);
      let rendered;
      if (col.key === MINIMUM_QUANTITY_COLUMN_KEY) {
        rendered = `<input class="input minimum-quantity-input" type="number" min="0" step="1" inputmode="numeric" value="${escapeHtml(val)}" data-action="minimum-quantity-edit" data-source-row="${rowNumber}" data-preview-index="${previewIndex}" aria-label="Минимальное количество для строки ${rowNumber}" title="Можно изменить минимальное количество для этой строки">`;
      } else if (col.key === 'parentid_name1') {
        rendered = renderCategoryCell(val, row, rowNumber, previewIndex);
      } else if (col.key === 'parentid_name2') {
        rendered = renderSubcategoryCell(val, row, rowNumber, previewIndex);
      } else if (col.key === 'name' && state.templateEditMode && (val.trim() || getMappedRowValue(row, 'barcode').trim() || getMappedRowValue(row, 'vendor_code').trim())) {
        const selectedClass = templateSelected ? ' is-selected' : '';
        const actionTitle = templateSelected ? 'Убрать товар из шаблона' : 'Добавить товар в шаблон';
        rendered = `<button type="button" class="template-name-toggle${selectedClass}" data-action="template-toggle" data-preview-index="${previewIndex}" data-source-row="${rowNumber}" aria-pressed="${templateSelected}" title="${actionTitle}">${escapeHtml(val || '(без наименования)')}</button>`;
      } else {
        rendered = renderCellValue(val, col.key);
      }
      const cellClasses = [];
      if (col.key === 'name' && templateSelected) cellClasses.push('template-name-selected');
      const isTemplateNameCell = col.key === 'name' && state.templateEditMode
        && (val.trim() || getMappedRowValue(row, 'barcode').trim() || getMappedRowValue(row, 'vendor_code').trim());
      if (isTemplateNameCell) cellClasses.push('template-name-cell');
      const cellClass = cellClasses.length ? ` class="${cellClasses.join(' ')}"` : '';
      const templateAction = isTemplateNameCell
        ? ` data-action="template-toggle" data-preview-index="${previewIndex}" title="${templateSelected ? 'Убрать товар из шаблона' : 'Добавить товар в шаблон'}"`
        : '';
      tds += `<td${cellClass}${templateAction}><div class="cell-content" title="${escapeHtml(val)}">${rendered}</div></td>`;
    });
    const rowClass = getMappedRowValue(row, 'prop_new').trim() === '1' ? ' is-new-item' : '';
    return `<tr class="data-row${rowClass}" data-source-row="${rowNumber}" data-display-index="${displayIndex}">${tds}</tr>`;
  }

  function toggleTemplateRow(previewIndex) {
    if (!state.templateEditMode) return;
    const row = state.inspect?.source?.preview_rows?.[previewIndex];
    if (!row) return;
    const rowNumber = getSourceRowNumber(previewIndex);
    const barcode = normalizeBarcode(getMappedRowValue(row, 'barcode'));
    const article = getMappedRowValue(row, 'vendor_code').trim();
    const name = getMappedRowValue(row, 'name').trim();
    const wasTemplatePreview = shouldFilterByTemplate();
    if (!barcode && !article && !name) {
      showToast('Для шаблона нужен хотя бы один идентификатор: штрихкод, артикул или наименование.', 'error');
      return;
    }

    const existingItem = getTemplateItemForRow(row);
    if (existingItem) {
      state.templateItems = state.templateItems.filter(item => item !== existingItem);
      rebuildTemplateIndex();
      state.templateDirty = true;
      state.templateRevision++;
      updateTemplateToolbar();
      if (wasTemplatePreview) refreshTemplatePreviewRows();
      else updateTemplateSelectionCell(previewIndex, false);
      scheduleTemplateSave();
      return;
    }

    state.templateItems.push({
      category: getEffectiveCategoryValue(row, rowNumber).trim(),
      subcategory: getEffectiveSubcategoryValue(row, rowNumber).trim(),
      barcode,
      article,
      name,
      values: collectTemplateValues(row),
    });
    rebuildTemplateIndex();
    state.templateDirty = true;
    state.templateRevision++;
    updateTemplateToolbar();
    if (wasTemplatePreview) refreshTemplatePreviewRows();
    else updateTemplateSelectionCell(previewIndex, true);
    scheduleTemplateSave();
  }

  function refreshTemplatePreviewRows() {
    resetQueuedTableImagePreloads();
    state.tableRows = getFilteredPreviewRows();
    state.renderedTableRange = null;
    renderVisibleTableRows(false);
    preloadUpcomingTableImages();
    updateStatusBar();
  }

  function updateTemplateSelectionCell(previewIndex, selected) {
    const cell = $('dataBody')?.querySelector(`td.template-name-cell[data-preview-index="${previewIndex}"]`);
    if (!cell) return;
    const actionTitle = selected ? 'Убрать товар из шаблона' : 'Добавить товар в шаблон';
    cell.classList.toggle('template-name-selected', selected);
    cell.title = actionTitle;
    const button = cell.querySelector('.template-name-toggle');
    if (button) {
      button.classList.toggle('is-selected', selected);
      button.setAttribute('aria-pressed', String(selected));
      button.title = actionTitle;
    }
  }

  function initDataTableInteractions() {
    const wrap = $('dataTableWrap');
    const tbody = $('dataBody');
    if (wrap) {
      wrap.addEventListener('scroll', () => {
        const scrollTop = wrap.scrollTop;
        state.tableScrollDirection = scrollTop >= state.tableLastScrollTop ? 1 : -1;
        state.tableLastScrollTop = scrollTop;
        if (state.tableScrollPending) return;
        state.tableScrollPending = true;
        window.requestAnimationFrame(() => {
          state.tableScrollPending = false;
          renderVisibleTableRows();
          preloadUpcomingTableImages();
        });
      }, { passive: true });
    }
    if (!tbody) return;

    tbody.addEventListener('pointerover', (event) => {
      const target = event.target;
      if (!target || typeof target.closest !== 'function') return;
      const image = target.closest('[data-img-src]');
      if (!image || !tbody.contains(image) || image.contains(event.relatedTarget)) return;
      cancelImagePreviewClose();
      const current = document.getElementById('imgModal');
      if (current?._anchorEl === image) return;
      openImageModal(image.getAttribute('data-img-src'), image);
    });
    tbody.addEventListener('pointerout', (event) => {
      const target = event.target;
      if (!target || typeof target.closest !== 'function') return;
      const image = target.closest('[data-img-src]');
      if (!image || !tbody.contains(image) || image.contains(event.relatedTarget)) return;
      const modal = document.getElementById('imgModal');
      if (modal && modal._anchorEl === image && modal.contains(event.relatedTarget)) return;
      scheduleImagePreviewClose(modal, 180);
    });

    tbody.addEventListener('input', (event) => {
      const input = event.target?.closest?.('[data-action="minimum-quantity-edit"]');
      if (!input || !tbody.contains(input)) return;
      const rowNumber = Number(input.getAttribute('data-source-row'));
      const value = String(input.value || '').trim();
      if (Number.isInteger(rowNumber) && rowNumber > 0 && (value === '' || /^\d+$/.test(value))) {
        state.minimumQuantityOverrides[String(rowNumber)] = value;
      }
    });

    tbody.addEventListener('change', (event) => {
      const input = event.target?.closest?.('[data-action="minimum-quantity-edit"]');
      if (!input || !tbody.contains(input)) return;
      const rowNumber = Number(input.getAttribute('data-source-row'));
      if (!Number.isInteger(rowNumber) || rowNumber < 1) return;
      const value = String(input.value || '').trim();
      if (value !== '' && (!/^\d+$/.test(value) || Number(value) < 0)) {
        input.value = getMinimumQuantityValue(
          state.inspect?.source?.preview_rows?.[Number(input.dataset.previewIndex)] || [],
          rowNumber,
        );
        showToast('Укажите целое неотрицательное количество', 'error');
        return;
      }
      state.minimumQuantityOverrides[String(rowNumber)] = value;
    });

    tbody.addEventListener('click', (event) => {
      const target = event.target;
      if (!target || typeof target.closest !== 'function') return;
      const templateButton = target.closest('[data-action="template-toggle"]');
      if (templateButton && tbody.contains(templateButton)) {
        event.preventDefault();
        event.stopPropagation();
        const previewIndex = Number(templateButton.getAttribute('data-preview-index'));
        if (Number.isInteger(previewIndex)) toggleTemplateRow(previewIndex);
        return;
      }
      const button = target.closest('[data-action="category-edit"], [data-action="subcategory-edit"]');
      if (button && tbody.contains(button)) {
        event.preventDefault();
        event.stopPropagation();
        const previewIndex = Number(button.getAttribute('data-preview-index'));
        const rowNumber = Number(button.getAttribute('data-source-row'));
        const row = state.inspect?.source?.preview_rows?.[previewIndex];
        const fieldKey = button.dataset.action === 'subcategory-edit' ? 'parentid_name2' : 'parentid_name1';
        if (!row || !Number.isInteger(rowNumber)) return;
        const pop = document.getElementById('categoryPopover');
        if (pop?.dataset.open === '1' && state.categoryPopoverMode === 'row'
          && state.categoryEditingRow?.rowNumber === rowNumber && state.categoryEditingRow?.fieldKey === fieldKey) {
          closeCategoryPopover();
          return;
        }
        openCategoryPopover(button, 'row', { row, rowNumber, previewIndex, fieldKey }, fieldKey);
        return;
      }

      const image = target.closest('[data-img-src]');
      if (image && tbody.contains(image)) {
        event.preventDefault();
        openImageModal(image.getAttribute('data-img-src'), image);
      }
    });
  }

  function renderCategoryCell(value, row, rowNumber, previewIndex) {
    if (getCategorySourceIndex() < 0) return renderCellValue(value, 'parentid_name1');
    const key = String(rowNumber);
    const category = getEffectiveCategoryValue(row, rowNumber).trim();
    const modified = Object.prototype.hasOwnProperty.call(state.categoryOverrides, key)
      || category !== getRawCategoryValue(row).trim();
    const productName = getMappedRowValue(row, 'name').trim();
    const article = getMappedRowValue(row, 'vendor_code').trim();
    const itemLabel = [productName, article ? 'Артикул: ' + article : ''].filter(Boolean).join(' · ')
      || ('строка источника ' + rowNumber);
    return `<button type="button" class="category-cell-edit${modified ? ' is-overridden' : ''}" data-action="category-edit" data-source-row="${rowNumber}" data-preview-index="${previewIndex}" title="Изменить категорию для ${escapeHtml(itemLabel)}"><span class="category-cell-value">${escapeHtml(category || '— выбрать категорию —')}</span><span class="category-cell-chevron" aria-hidden="true">▾</span></button>${modified ? '<span class="category-cell-modified">изменена</span>' : ''}`;
  }

  function renderSubcategoryCell(value, row, rowNumber, previewIndex) {
    if (getFilterSourceIndex('parentid_name2') < 0) return renderCellValue(value, 'parentid_name2');
    const key = String(rowNumber);
    const subcategory = getEffectiveSubcategoryValue(row, rowNumber).trim();
    const modified = Object.prototype.hasOwnProperty.call(state.subcategoryOverrides, key)
      || subcategory !== getMappedRowValue(row, 'parentid_name2').trim();
    const productName = getMappedRowValue(row, 'name').trim();
    const article = getMappedRowValue(row, 'vendor_code').trim();
    const itemLabel = [productName, article ? 'Артикул: ' + article : ''].filter(Boolean).join(' · ')
      || ('строка источника ' + rowNumber);
    return `<button type="button" class="category-cell-edit${modified ? ' is-overridden' : ''}" data-action="subcategory-edit" data-source-row="${rowNumber}" data-preview-index="${previewIndex}" title="Изменить подкатегорию для ${escapeHtml(itemLabel)}"><span class="category-cell-value">${escapeHtml(subcategory || '— выбрать подкатегорию —')}</span><span class="category-cell-chevron" aria-hidden="true">▾</span></button>${modified ? '<span class="category-cell-modified">изменена</span>' : ''}`;
  }

  function renderCellValue(value, colKey) {
    const v = String(value ?? '');
    if (!v.trim()) return '';

    // Defer offscreen thumbnails and decode them without blocking table rendering.
    if (colKey === 'media_img' && isImageUrl(v)) {
      const safe = escapeHtml(v);
      const thumbnail = escapeHtml(getTableThumbnailURL(v));
      return `
        <div class="cell-img-wrap">
          <img class="cell-img-thumb" alt="фото" loading="lazy" decoding="async" data-thumb-src="${thumbnail}" data-img-src="${safe}" title="Нажмите, чтобы открыть" onerror="if(this.dataset.directFallback!=='1'){this.dataset.directFallback='1';this.src=this.dataset.imgSrc;}else{this.style.display='none';this.nextElementSibling && (this.nextElementSibling.style.display='inline');}">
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
    const loadedPositionCount = document.getElementById('loadedPositionCount');
    const rowsBadge = document.getElementById('rowsBadge');
    const mapBadge = document.getElementById('mapBadge');
    const notice = document.getElementById('tableNotice');
    const statusBottom = document.getElementById('statusBottom');
    const clearTableButton = document.getElementById('btnClearTable');
    if (clearTableButton) clearTableButton.disabled = state.busy || !state.inspect;

    if (!state.inspect) {
      if (fileBadge) { fileBadge.textContent = 'Файл не загружен'; fileBadge.className = 'status-item muted'; }
      if (loadedPositionCount) loadedPositionCount.textContent = 'Загружено: 0 поз.';
      if (rowsBadge) rowsBadge.textContent = '';
      if (mapBadge) mapBadge.textContent = '';
      if (notice) { notice.classList.add('hidden'); notice.innerHTML = ''; }
      if (statusBottom) statusBottom.textContent = '';
      return;
    }

    const src = state.inspect.source;
    if (fileBadge) { fileBadge.innerHTML = '<strong>Файл:</strong> ' + escapeHtml(src.file_name); fileBadge.className = 'status-item'; }
    if (loadedPositionCount) loadedPositionCount.textContent = 'Загружено: ' + (Number(src.total_rows) || 0) + ' поз.';
    const hasColumnFilters = Object.values(state.columnFilters || {}).some(value => normalizeFilterSelection(value) !== null);
    const rowCountLabel = shouldFilterByTemplate() || state.categoryFilter || state.importerFilter || state.noveltyOnly || hasColumnFilters
      ? state.tableRows.length + ' / ' + src.total_rows
      : String(src.total_rows);
    if (rowsBadge) { rowsBadge.innerHTML = '<strong>Строк:</strong> ' + escapeHtml(rowCountLabel); rowsBadge.className = 'status-item'; }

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
      warnings.push('Не сопоставлены: ' + names.join(', ') + more + '. Выберите исходные столбцы в таблице настроек загрузки и при необходимости сохраните точное сопоставление для поставщика.');
    }

    return warnings;
  }

  // ---------- Image modal / float preview ----------
  let imagePreviewCloseTimer = null;

  function cancelImagePreviewClose() {
    if (imagePreviewCloseTimer !== null) {
      clearTimeout(imagePreviewCloseTimer);
      imagePreviewCloseTimer = null;
    }
  }

  function scheduleImagePreviewClose(expectedModal, delay = 160) {
    cancelImagePreviewClose();
    imagePreviewCloseTimer = setTimeout(() => {
      imagePreviewCloseTimer = null;
      const current = document.getElementById('imgModal');
      if (!current || (expectedModal && current !== expectedModal)) return;
      const anchor = current._anchorEl;
      if (anchor?.matches(':hover') || current.matches(':hover')) return;
      closeImageModal();
    }, delay);
  }

  function openImageModal(src, anchorEl) {
    if (!src) return;
    closeImageModal();
    const modal = document.createElement('div');
    modal.className = 'img-float';
    modal.id = 'imgModal';
    modal.innerHTML = `<img src="${escapeHtml(src)}" alt="preview">`;
    modal._anchorEl = anchorEl;
    modal.addEventListener('pointerenter', cancelImagePreviewClose);
    modal.addEventListener('pointerleave', (event) => {
      if (anchorEl && anchorEl.contains && anchorEl.contains(event.relatedTarget)) {
        cancelImagePreviewClose();
        return;
      }
      scheduleImagePreviewClose(modal, 140);
    });
    (document.querySelector('.app') || document.body).appendChild(modal);

    const place = () => {
      if (!anchorEl || !anchorEl.getBoundingClientRect) {
        modal.style.left = (20 / APP_UI_SCALE) + 'px';
        modal.style.top = (20 / APP_UI_SCALE) + 'px';
        return;
      }
      const rawRect = anchorEl.getBoundingClientRect();
      const r = {
        left: appCoordinate(rawRect.left),
        top: appCoordinate(rawRect.top),
      };
      const viewport = appViewport();
      const img = modal.querySelector('img');
      // Reset sizing so measurements are fresh on each placement.
      modal.style.transform = '';
      modal.style.maxWidth = '';
      if (img) {
        img.style.maxWidth = '';
        img.style.maxHeight = '';
      }

      const gap = 10 / APP_UI_SCALE;
      const availableLeft = Math.max(0, r.left - gap - 8 / APP_UI_SCALE);
      const desiredWidth = Math.min(420 / APP_UI_SCALE, Math.round(viewport.width * 0.55));
      // Keep the preview at its original visual size whenever possible. If the
      // thumbnail is near the viewport edge, shrink it instead of flipping right.
      const previewWidth = Math.max(80 / APP_UI_SCALE, Math.min(desiredWidth, availableLeft || 80 / APP_UI_SCALE));
      modal.style.width = previewWidth + 'px';
      modal.style.maxWidth = previewWidth + 'px';
      if (img) {
        const desiredImageWidth = Math.max(68 / APP_UI_SCALE, previewWidth - 12 / APP_UI_SCALE);
        const viewportImageLimit = Math.min(400 / APP_UI_SCALE, viewport.width * 0.55 - 12 / APP_UI_SCALE);
        img.style.maxWidth = Math.min(desiredImageWidth, viewportImageLimit) + 'px';
        img.style.maxHeight = 'calc(97.5vh - 15px)';
      }

      const mw = modal.offsetWidth || previewWidth;
      const mh = modal.offsetHeight || 280;
      // Do not clamp left to the thumbnail's right side; negative values are
      // intentional on very narrow viewports so the preview never opens right.
      const left = r.left - mw - gap;
      const edge = 8 / APP_UI_SCALE;
      let top = r.top - edge;
      if (top + mh > viewport.height - edge) top = Math.max(edge, viewport.height - mh - edge);
      if (top < edge) top = edge;

      modal.style.left = left + 'px';
      modal.style.top = top + 'px';
    };

    const img = modal.querySelector('img');
    if (img) img.addEventListener('load', place);
    requestAnimationFrame(place);
    setTimeout(place, 30);

    const onDocClick = (e) => {
      if (modal.contains(e.target)) return;
      if (anchorEl && anchorEl.contains && anchorEl.contains(e.target)) return;
      closeImageModal();
    };
    const onScroll = () => closeImageModal();
    modal._onDocClick = onDocClick;
    modal._onScroll = onScroll;
    setTimeout(() => document.addEventListener('mousedown', onDocClick), 0);
    window.addEventListener('scroll', onScroll, true);
    document.addEventListener('keydown', onImageModalKey);
  }

  function closeImageModal() {
    cancelImagePreviewClose();
    const m = document.getElementById('imgModal');
    if (m) {
      if (m._onDocClick) document.removeEventListener('mousedown', m._onDocClick);
      if (m._onScroll) window.removeEventListener('scroll', m._onScroll, true);
      m.remove();
    }
    document.removeEventListener('keydown', onImageModalKey);
  }

  function onImageModalKey(e) {
    if (e.key === 'Escape') closeImageModal();
  }

  // ---------- Column resizing ----------
  const columnWidths = {}; // key -> px; persisted in config.settings.column_widths

  function restoreColumnWidths(cfg) {
    Object.keys(columnWidths).forEach(key => delete columnWidths[key]);
    const saved = cfg?.settings?.column_widths || {};
    Object.entries(saved).forEach(([key, rawWidth]) => {
      const width = Number(rawWidth);
      if (Number.isFinite(width) && width >= 60) columnWidths[key] = Math.min(1400, Math.round(width));
    });
  }

  function getColWidth(key) {
    const savedWidth = columnWidths[key];
    if (savedWidth) return key === 'media_img' ? Math.round(savedWidth / APP_UI_SCALE) : savedWidth;
    // Defaults are expressed in the original, unscaled UI coordinates.
    const defaults = {
      [ROW_NUMBER_COLUMN_KEY]: 46,
      parentid_name1: 180,
      parentid_name2: 180,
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
      [SUPPLIER_LEAD_TIME_COLUMN_KEY]: 140,
      [SUPPLIER_DELIVERY_COLUMN_KEY]: 220,
      prop_length: 110,
      prop_width: 110,
      prop_height: 110,
      prop_weight_gross: 110,
      prop_unit: 90,
      prop_manufacturer: 220,
      prop_importer: 240,
      media_img: 180,
    };
    const width = defaults[key] || 140;
    return key === 'media_img' ? Math.round(width / APP_UI_SCALE) : width;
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
    const startX = appCoordinate(e.clientX);
    const startWidth = appCoordinate(th.getBoundingClientRect().width);
    handle.classList.add('resizing');

    function onMove(ev) {
      const dx = appCoordinate(ev.clientX) - startX;
      const minWidth = key === 'media_img' ? 60 / APP_UI_SCALE : 60;
      const newW = Math.max(minWidth, Math.round(startWidth + dx));
      columnWidths[key] = key === 'media_img' ? Math.round(newW * APP_UI_SCALE) : newW;
      applyColumnWidth(key, newW);
    }
    function onUp() {
      handle.classList.remove('resizing');
      document.removeEventListener('mousemove', onMove);
      document.removeEventListener('mouseup', onUp);
      const width = columnWidths[key];
      if (state.config && width) {
        state.config.settings = state.config.settings || {};
        state.config.settings.column_widths = state.config.settings.column_widths || {};
        state.config.settings.column_widths[key] = width;
        markConfigDirty();
      }
    }
    document.addEventListener('mousemove', onMove);
    document.addEventListener('mouseup', onUp);
  }

  function applyColumnWidth(key, widthPx) {
    const table = $('dataTable');
    if (!table) return;
    if (key === ROW_NUMBER_COLUMN_KEY) table.style.setProperty('--row-number-width', widthPx + 'px');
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
    applyColumnWidth(ROW_NUMBER_COLUMN_KEY, getColWidth(ROW_NUMBER_COLUMN_KEY));
  }

  function syncHeaderStickyTops() {
    const table = document.getElementById('dataTable');
    if (!table) return;
    const firstRow = table.querySelector('thead tr.head-numbers');
    if (!firstRow) return;
    const h = appCoordinate(firstRow.getBoundingClientRect().height);
    table.querySelectorAll('thead tr.head-names th').forEach(th => {
      th.style.top = h + 'px';
    });
  }

  // ---------- File upload / inspect / convert ----------
  function openTemplateSaveDialog(file = null) {
    const supplier = String(state.config?.selected_supplier || '').trim();
    if (!supplier && !file) {
      showToast('Сначала выберите поставщика кнопкой «Поставщики»', 'error');
      return;
    }
    if (!Array.isArray(state.config?.suppliers) || state.config.suppliers.length === 0) {
      showToast('Сначала добавьте поставщика в настройках', 'error');
      return;
    }
    state.pendingTemplateFile = file;
    renderSupplierPicker();
    const supplierSelect = $('templateSaveSupplier');
    if (supplierSelect) supplierSelect.value = supplier;
    updateTemplateSaveDialogMode();
    $('templateSaveDialog').classList.remove('hidden');
  }

  async function confirmTemplateSave() {
    const supplier = String($('templateSaveSupplier').value || '').trim();
    if (!supplier) {
      showToast('Выберите поставщика для шаблона', 'error');
      return;
    }
    const importing = !!state.pendingTemplateFile;
    if (importing && state.templateDirty && state.templateSupplier
      && state.templateSupplier.toLowerCase() !== supplier.toLowerCase()) {
      showToast('Сначала сохраните изменения текущего шаблона, затем импортируйте шаблон поставщика', 'warn');
      return;
    }
    try {
      setBusy(true);
      if (importing) {
        const form = new FormData();
        form.append('file', state.pendingTemplateFile);
        form.append('supplier', supplier);
        const result = await api('/api/template/import', { method: 'POST', body: form });
        state.templateSupplier = result.template.supplier;
        state.templateDate = String(result.template.date || '');
        setTemplateItems(result.template.items || [], false);
        state.templateLoaded = true;
        state.templateLoadError = false;
        state.pendingTemplateFile = null;
        $('templateFileInput').value = '';
      } else {
        state.templateSupplier = supplier;
        await saveTemplate(false, true);
      }
      if (state.config && supplier && state.config.selected_supplier !== supplier) {
        state.config.selected_supplier = supplier;
        state.importSettingsSupplier = supplier;
        renderSupplierSettings();
        renderSelectedSupplierBadge();
        markConfigDirty();
      }
      $('templateSaveDialog').classList.add('hidden');
      renderSupplierPicker();
      renderDataTable();
      showToast(importing ? 'Шаблон импортирован для поставщика' : 'Шаблон поставщика сохранён', 'success');
    } catch (err) {
      showToast((importing ? 'Не удалось импортировать шаблон: ' : 'Не удалось сохранить шаблон: ') + err.message, 'error');
    } finally {
      setBusy(false);
    }
  }

  async function clearTemplateForSupplier() {
    const supplier = state.templateSupplier;
    if (!supplier || state.templateItems.length === 0) {
      showToast('Шаблон уже пуст', 'warn');
      return;
    }
    if (!window.confirm('Очистить шаблон поставщика «' + supplier + '»? Все ' + state.templateItems.length + ' поз. будут удалены.')) return;
    const previousItems = state.templateItems;
    const previousDate = state.templateDate;
    try {
      setBusy(true);
      setTemplateItems([], true);
      state.templateDate = '';
      renderDataTable();
      await saveTemplate(false, true);
      renderSupplierPicker();
      showToast('Шаблон поставщика «' + supplier + '» очищен', 'success');
    } catch (err) {
      setTemplateItems(previousItems, true);
      state.templateDate = previousDate;
      renderDataTable();
      showToast('Не удалось очистить шаблон: ' + err.message, 'error');
    } finally {
      setBusy(false);
    }
  }

  function closeTemplateTransferDialog() {
    $('templateTransferDialog').classList.add('hidden');
  }

  function openTemplateTransferDialog() {
    if (!state.templateLoaded || !state.templateSupplier || state.templateItems.length === 0) {
      showToast('Для переноса сначала загрузите шаблон поставщика', 'warn');
      return;
    }
    if (state.templateDirty) {
      showToast('Сначала сохраните изменения шаблона', 'warn');
      return;
    }
    const source = state.templateSupplier;
    const destinations = (Array.isArray(state.config?.suppliers) ? state.config.suppliers : [])
      .filter(name => String(name).toLowerCase() !== source.toLowerCase());
    const select = $('templateTransferSupplier');
    select.innerHTML = destinations.length
      ? destinations.map(name => `<option value="${escapeHtml(name)}">${escapeHtml(name)}</option>`).join('')
      : '<option value="">Нет других поставщиков</option>';
    select.disabled = destinations.length === 0;
    $('btnConfirmTemplateTransfer').disabled = destinations.length === 0;
    $('templateTransferSourceLabel').textContent = `Источник: ${source}${state.templateDate ? ' · ' + formatTemplateDate(state.templateDate) : ''} · ${state.templateItems.length} поз.`;
    $('templateTransferDialog').classList.remove('hidden');
  }

  async function confirmTemplateTransfer() {
    const source = String(state.templateSupplier || '').trim();
    const destination = String($('templateTransferSupplier').value || '').trim();
    if (!source || !destination) {
      showToast('Выберите поставщика-получателя', 'error');
      return;
    }
    try {
      setBusy(true);
      const result = await api('/api/templates/transfer', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ source, destination }),
      });
      const template = result.template || {};
      state.config.selected_supplier = destination;
      state.importSettingsSupplier = destination;
      state.templateSupplier = String(template.supplier || destination);
      state.templateDate = String(template.date || '');
      setTemplateItems(template.items || [], false);
      state.templateLoaded = true;
      state.templateLoadError = false;
      state.categoryOverrides = {};
      state.subcategoryOverrides = {};
      state.columnFilters = {};
      closeTemplateTransferDialog();
      renderSupplierSettings();
      renderSelectedSupplierBadge();
      renderSupplierPicker();
      renderDataTable();
      renderConfig();
      markConfigDirty();
      showToast(`Шаблон перенесён: ${source} → ${destination}`, 'success');
    } catch (err) {
      showToast('Не удалось перенести шаблон: ' + err.message, 'error');
    } finally {
      setBusy(false);
    }
  }

  async function handleTemplateFile(file) {
    if (!file.name || !file.name.toLowerCase().endsWith('.xlsx')) {
      showToast('Поддерживаются только файлы шаблона .xlsx', 'error');
      return;
    }
    openTemplateSaveDialog(file);
  }

  function persistTemplateOnPageHide() {
    if (!state.templateDirty || !state.templateSupplier) return;
    const body = JSON.stringify({ supplier: state.templateSupplier, date: state.templateDate, items: state.templateItems });
    void fetch('/api/templates', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body,
      keepalive: true,
    });
  }

  function setTemplateMenuOpen(open) {
    const menu = $('templateMenu');
    const button = $('btnTemplateMenu');
    if (!menu || !button) return;
    menu.classList.toggle('hidden', !open);
    button.setAttribute('aria-expanded', String(open));
  }

  function setSupplierMenuOpen(open) {
    const menu = $('supplierMenu');
    const button = $('btnSupplierMenu');
    if (!menu || !button) return;
    menu.classList.toggle('hidden', !open);
    button.setAttribute('aria-expanded', String(open));
  }

  function selectActiveSupplier(supplier) {
    supplier = String(supplier || '').trim();
    if (!supplier || !state.config?.suppliers?.includes(supplier)) return false;
    const previous = String(state.config.selected_supplier || '').trim();
    if (state.templateDirty && state.templateSupplier && state.templateSupplier.toLowerCase() !== supplier.toLowerCase()) {
      showToast('Сначала сохраните текущий шаблон, затем переключите поставщика', 'warn');
      const picker = $('activeSupplierSelect');
      if (picker) picker.value = previous;
      return false;
    }
    if (previous.toLowerCase() === supplier.toLowerCase() && state.templateLoaded) return true;
    state.config.selected_supplier = supplier;
    state.importSettingsSupplier = supplier;
    state.templateSupplier = supplier;
    state.legacyTemplateAvailable = false;
    state.templateDate = '';
    state.templateLoaded = false;
    setTemplateItems([], false);
    state.categoryOverrides = {};
    state.subcategoryOverrides = {};
    state.columnFilters = {};
    renderSupplierSettings();
    renderSelectedSupplierBadge();
    renderSupplierPicker();
    renderDataTable();
    renderConfig();
    markConfigDirty();
    void loadTemplate(supplier, true).catch((err) => {
      state.templateLoadError = true;
      updateTemplateToolbar();
      showToast('Не удалось загрузить шаблон поставщика: ' + err.message, 'error');
    });
    return true;
  }

  function initSupplierPickerControls() {
    const container = $('supplierMenuContainer');
    const button = $('btnSupplierMenu');
    button.addEventListener('click', () => {
      const menu = $('supplierMenu');
      const open = !!menu?.classList.contains('hidden');
      if (open) setTemplateMenuOpen(false);
      setSupplierMenuOpen(open);
    });
    document.addEventListener('mousedown', (event) => {
      if (container && !container.contains(event.target)) setSupplierMenuOpen(false);
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && !$('supplierMenu')?.classList.contains('hidden')) {
        setSupplierMenuOpen(false);
        button.focus();
      }
    });
    $('activeSupplierSelect').addEventListener('change', () => {
      selectActiveSupplier($('activeSupplierSelect').value);
    });
  }

  function initTemplateControls() {
    const menuContainer = $('templateMenuContainer');
    const menuButton = $('btnTemplateMenu');
    menuButton.addEventListener('click', () => {
      const menu = $('templateMenu');
      const open = !!menu?.classList.contains('hidden');
      if (open) setSupplierMenuOpen(false);
      setTemplateMenuOpen(open);
    });
    document.addEventListener('mousedown', (event) => {
      if (menuContainer && !menuContainer.contains(event.target)) setTemplateMenuOpen(false);
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && !$('templateMenu')?.classList.contains('hidden')) {
        setTemplateMenuOpen(false);
        menuButton.focus();
      }
    });

    $('btnSaveTemplate').addEventListener('click', () => {
      setTemplateMenuOpen(false);
      openTemplateSaveDialog();
    });
    $('btnLoadTemplate').addEventListener('click', () => {
      setTemplateMenuOpen(false);
      $('templateFileInput').click();
    });
    $('btnImportLegacyTemplate').addEventListener('click', () => {
      setTemplateMenuOpen(false);
      void importLegacyTemplateForSelectedSupplier();
    });
    $('btnTransferTemplate').addEventListener('click', () => {
      setTemplateMenuOpen(false);
      openTemplateTransferDialog();
    });
    $('btnClearTemplate').addEventListener('click', () => {
      setTemplateMenuOpen(false);
      void clearTemplateForSupplier();
    });
    $('btnConfirmTemplateTransfer').addEventListener('click', confirmTemplateTransfer);
    $('btnCloseTemplateTransfer').addEventListener('click', closeTemplateTransferDialog);
    $('btnCancelTemplateTransfer').addEventListener('click', closeTemplateTransferDialog);
    $('templateTransferDialog').addEventListener('mousedown', (event) => {
      if (event.target === $('templateTransferDialog')) closeTemplateTransferDialog();
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && !$('templateTransferDialog').classList.contains('hidden')) closeTemplateTransferDialog();
    });
    $('templateFileInput').addEventListener('change', () => {
      const file = $('templateFileInput').files && $('templateFileInput').files[0];
      if (file) void handleTemplateFile(file);
    });
    $('btnConfirmTemplateSave').addEventListener('click', confirmTemplateSave);
    $('btnCancelTemplateSave').addEventListener('click', () => {
      state.pendingTemplateFile = null;
      $('templateSaveDialog').classList.add('hidden');
      $('templateFileInput').value = '';
    });
    $('btnCloseTemplateSave').addEventListener('click', () => {
      state.pendingTemplateFile = null;
      $('templateSaveDialog').classList.add('hidden');
      $('templateFileInput').value = '';
    });
    $('templateSaveDialog').addEventListener('mousedown', (event) => {
      if (event.target === $('templateSaveDialog')) {
        state.pendingTemplateFile = null;
        $('templateSaveDialog').classList.add('hidden');
        $('templateFileInput').value = '';
      }
    });
    $('btnTemplateMode').addEventListener('click', () => {
      state.templateEditMode = !state.templateEditMode;
      if (state.templateEditMode) state.templatePreview = false;
      setTemplateMenuOpen(false);
      updateTemplateToolbar();
      renderDataTable();
    });
    $('btnTemplatePreview').addEventListener('click', () => {
      if (state.templateItems.length === 0) return;
      state.templatePreview = !state.templatePreview;
      if (state.templatePreview) state.templateEditMode = false;
      setTemplateMenuOpen(false);
      updateTemplateToolbar();
      renderDataTable();
    });
    updateTemplateToolbar();
    window.addEventListener('pagehide', persistTemplateOnPageHide);
  }

  function setSettingsMenuOpen(open) {
    const menu = $('settingsMenu');
    const button = $('btnSettingsMenu');
    if (!menu || !button) return;
    menu.classList.toggle('hidden', !open);
    button.setAttribute('aria-expanded', String(open));
  }

  function updateOutputDirectoryControls(directory) {
    const path = String(directory || '').trim();
    const chooseButton = $('btnStorageSettings');
    if (chooseButton) {
      chooseButton.title = path
        ? 'Текущая папка: ' + path
        : 'Сначала выберите папку для сохранения файлов';
      chooseButton.setAttribute('aria-label', path ? 'Изменить папку сохранения' : 'Выбрать папку сохранения');
    }
  }

  async function persistTemplateToCurrentStorage() {
    if (!state.templateLoaded || (!state.templateDirty && state.templateItems.length === 0)) return;
    await saveTemplate(false, true);
  }

  async function chooseOutputDirectory() {
    const button = $('btnStorageSettings');
    if (button) button.disabled = true;
    try {
      const response = await api('/api/output-directory/select', { method: 'POST' });
      if (response.canceled) return;
      if (!state.config) state.config = { settings: {} };
      state.config.settings = state.config.settings || {};
      state.config.settings.output_directory = response.output_directory || '';
      updateOutputDirectoryControls(response.output_directory);
      await persistTemplateToCurrentStorage();
      if (response.warning) {
        showToast(response.warning, 'error');
      } else {
        showToast('Папка сохранения выбрана: ' + response.output_directory, 'success');
      }
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      if (button) button.disabled = false;
    }
  }

  function setMailSettingsDialogOpen(open) {
    const dialog = $('mailSettingsDialog');
    if (!dialog) return;
    dialog.classList.toggle('hidden', !open);
    if (open) {
      setSettingsMenuOpen(false);
      void loadMailSettings().catch((err) => {
        setStatusMessage('mailSettingsStatus', 'Не удалось загрузить настройки почты: ' + err.message, 'error');
      });
      window.setTimeout(() => $('mailHost')?.focus(), 30);
    } else {
      $('btnSettingsMenu')?.focus();
    }
  }

  function setStatusMessage(elementId, message, type = '') {
    const element = $(elementId);
    if (!element) return;
    element.textContent = message;
    element.className = 'settings-save-status' + (type ? ' ' + type : '');
  }

  function updateMailStatus(response) {
    state.mailConfigured = !!response?.configured;
    state.mailPasswordConfigured = !!response?.password_configured;
    const passwordStatus = $('mailPasswordStatus');
    if (passwordStatus) {
      passwordStatus.textContent = state.mailPasswordConfigured
        ? 'Пароль сохранён в зашифрованном виде.'
        : 'Пароль ещё не сохранён. Для SMTP без авторизации оставьте логин и пароль пустыми.';
    }
    const clearButton = $('btnClearMailPassword');
    if (clearButton) clearButton.disabled = !state.mailPasswordConfigured;
    const emailButton = $('btnSaveToEmail');
    if (emailButton) {
      emailButton.disabled = !state.lastOutputId;
      emailButton.title = state.mailConfigured ? 'Отправить последний созданный файл' : 'Сначала заполните настройки почты';
    }
  }

  async function loadMailSettings() {
    const response = await api('/api/mail/settings');
    const settings = response.settings || {};
    $('mailHost').value = settings.host || '';
    $('mailPort').value = settings.port || 587;
    $('mailSecurity').value = settings.security === 'ssl' ? 'ssl' : 'starttls';
    $('mailUsername').value = settings.username || '';
    $('mailFrom').value = settings.from || '';
    $('mailRecipient').value = settings.recipient || '';
    $('mailPassword').value = '';
    updateMailStatus(response);
  }

  async function saveMailSettings(clearPassword = false) {
    const saveButton = $('btnSaveMailSettings');
    if (saveButton) saveButton.disabled = true;
    setStatusMessage('mailSettingsStatus', 'Сохранение…');
    const payload = {
      host: $('mailHost').value.trim(),
      port: parseInt($('mailPort').value, 10) || 587,
      security: $('mailSecurity').value,
      username: $('mailUsername').value.trim(),
      from: $('mailFrom').value.trim(),
      recipient: $('mailRecipient').value.trim(),
      clear_password: !!clearPassword,
    };
    if (!clearPassword) payload.password = $('mailPassword').value;
    try {
      const response = await api('/api/mail/settings', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      $('mailPassword').value = '';
      updateMailStatus(response);
      if (response.warning) {
        setStatusMessage('mailSettingsStatus', 'Применено (не сохранено на диск)', 'error');
        showToast(response.warning, 'error');
      } else {
        setStatusMessage('mailSettingsStatus', clearPassword ? 'Сохранённый пароль удалён' : 'Настройки почты сохранены', 'success');
        showToast(clearPassword ? 'Сохранённый пароль удалён' : 'Настройки почты сохранены', 'success');
      }
    } catch (err) {
      setStatusMessage('mailSettingsStatus', err.message, 'error');
      showToast(err.message, 'error');
    } finally {
      if (saveButton) saveButton.disabled = false;
    }
  }

  async function sendLastOutputToEmail() {
    if (!state.lastOutputId) {
      showToast('Сначала создайте файл кнопкой «Выгрузить»', 'error');
      return;
    }
    if (!state.mailConfigured) {
      setStatusMessage('mailSettingsStatus', 'Сначала заполните и сохраните настройки SMTP', 'error');
      setMailSettingsDialogOpen(true);
      return;
    }
    const sendButton = $('btnSaveToEmail');
    if (sendButton) sendButton.disabled = true;
    setBusy(true);
    try {
      const response = await api('/api/mail/send', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ download_id: state.lastOutputId }),
      });
      showToast(response.message || 'Файл отправлен на почту', 'success');
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setBusy(false);
      if (sendButton) sendButton.disabled = !state.lastOutputId;
    }
  }

  async function handleUpdateFile(file) {
    if (!file) return;
    const selectedName = String(file.name || '').trim();
    const archiveName = selectedName.replace(/\s+\(\d+\)(?=\.zip$)/i, '');
    if (!/^sayt-vigruzka-[a-z0-9._-]+-update\.zip$/i.test(archiveName)) {
      showToast('Нужен архив обновления «sayt-vigruzka-*-update.zip». Выбрано: «' + (selectedName || 'без имени') + '».', 'error');
      $('updateFileInput').value = '';
      return;
    }
    if (!confirm('Применить обновление? Программа закроется, заменит текущий файл без переустановки и запустится снова.')) {
      $('updateFileInput').value = '';
      return;
    }
    setBusy(true);
    try {
      const form = new FormData();
      form.append('file', file, archiveName);
      const response = await api('/api/update', { method: 'POST', body: form });
      showToast(response.message || 'Обновление подготовлено', 'success');
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setBusy(false);
      $('updateFileInput').value = '';
    }
  }

  function clearCurrentTable() {
    if (state.busy) {
      showToast('Дождитесь завершения текущей операции', 'warn');
      return;
    }
    if (!state.inspect) return;

    closeCategoryPopover();
    state.sourceToken = null;
    state.inspect = null;
    state.inspectSupplier = '';
    state.lastFile = null;
    state.mapping = {};
    state.compositeMapping = {};
    state.categoryFilter = '';
    state.importerFilter = '';
    state.noveltyOnly = false;
    state.categorySelected = '';
    state.categoryPopoverMode = 'filter';
    state.categoryPopoverFilterKey = 'parentid_name1';
    state.categoryEditingRow = null;
    state.categoryOverrides = {};
    state.subcategoryOverrides = {};
    state.columnFilters = {};
    state.minimumQuantityOverrides = {};
    state.categoryOptions = [];
    state.categoryOptionsKey = '';
    state.categoryOptionsLoading = false;
    state.categoryRequest++;
    state.templatePreview = false;
    state.templateEditMode = false;

    const fileInput = $('fileInput');
    if (fileInput) fileInput.value = '';
    const sheetSelect = $('sheetSelect');
    if (sheetSelect) {
      sheetSelect.innerHTML = '';
      sheetSelect.disabled = true;
    }
    const saveButton = $('btnSave');
    if (saveButton) saveButton.disabled = true;
    const reinspectButton = $('btnReinspect');
    if (reinspectButton) reinspectButton.disabled = true;
    const rememberButton = $('btnRememberRules');
    if (rememberButton) rememberButton.disabled = true;
    const tableWrap = $('dataTableWrap');
    if (tableWrap) tableWrap.scrollTop = 0;

    updateTemplateToolbar();
    renderDataTable();
    updateStatusBar();
    switchTab('table');
    showToast('Таблица очищена. Можно загрузить другой файл.', 'success');
  }

  function initSettingsDropdown() {
    const container = $('settingsMenuContainer');
    const button = $('btnSettingsMenu');
    button.addEventListener('click', () => {
      setSettingsMenuOpen(!!$('settingsMenu')?.classList.contains('hidden'));
    });
    document.addEventListener('mousedown', (event) => {
      if (container && !container.contains(event.target)) setSettingsMenuOpen(false);
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && !$('settingsMenu')?.classList.contains('hidden')) {
        setSettingsMenuOpen(false);
        button.focus();
      }
    });

    $('btnSaveFields').addEventListener('click', () => {
      setSettingsMenuOpen(false);
      void flushConfigSave({ silent: false });
    });
    $('btnSaveSettings').addEventListener('click', () => {
      setSettingsMenuOpen(false);
      void flushConfigSave({ silent: false });
    });
    $('btnClearTable').addEventListener('click', () => {
      setSettingsMenuOpen(false);
      clearCurrentTable();
    });
    $('btnStorageSettings').addEventListener('click', () => {
      setSettingsMenuOpen(false);
      void chooseOutputDirectory();
    });
    $('btnMailSettings').addEventListener('click', () => {
      setSettingsMenuOpen(false);
      setMailSettingsDialogOpen(true);
    });
    $('btnAppUpdate').addEventListener('click', () => {
      setSettingsMenuOpen(false);
      $('updateFileInput').click();
    });
    $('updateFileInput').addEventListener('change', () => {
      const file = $('updateFileInput').files && $('updateFileInput').files[0];
      if (file) void handleUpdateFile(file);
    });

  }

  function initMailControls() {
    $('btnSaveMailSettings').addEventListener('click', () => { void saveMailSettings(false); });
    $('btnClearMailPassword').addEventListener('click', () => {
      if (confirm('Удалить сохранённый пароль SMTP?')) void saveMailSettings(true);
    });
    $('btnCloseMailSettings').addEventListener('click', () => setMailSettingsDialogOpen(false));
    $('btnCloseMailSettingsFooter').addEventListener('click', () => setMailSettingsDialogOpen(false));
    $('mailSettingsDialog').addEventListener('click', (event) => {
      if (event.target === $('mailSettingsDialog')) setMailSettingsDialogOpen(false);
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && !$('mailSettingsDialog').classList.contains('hidden')) {
        setMailSettingsDialogOpen(false);
        event.stopPropagation();
      }
    });
  }

  function initUpload() {
    $('btnLoad').addEventListener('click', () => $('fileInput').click());
    $('fileInput').addEventListener('change', () => {
      const f = $('fileInput').files && $('fileInput').files[0];
      if (f) handleFile(f);
    });

    $('btnSave').addEventListener('click', doConvert);
    $('btnSaveToEmail').addEventListener('click', () => {
      setSettingsMenuOpen(false);
      void sendLastOutputToEmail();
    });
  }

  function getHeaderRow() {
    const profileName = String(state.importSettingsSupplier || state.config?.selected_supplier || '').trim();
    const profileRow = Number(getSupplierImportProfile(profileName).header_row);
    const el = $('headerRowInput');
    if (el) {
      const v = parseInt(el.value, 10);
      if (v > 0) return v;
    }
    if (profileRow > 0) return profileRow;
    if (state.config && state.config.settings && state.config.settings.header_row > 0) {
      return state.config.settings.header_row;
    }
    return 1;
  }

  function getSelectedSheet() {
    const el = $('sheetSelect');
    if (el && el.value) return el.value;
    const profileName = String(state.importSettingsSupplier || state.config?.selected_supplier || '').trim();
    return String(getSupplierImportProfile(profileName).sheet_name || '');
  }

  async function handleFile(file, isReinspect = false) {
    const name = file.name || '';
    if (!String(state.config?.selected_supplier || '').trim()) {
      showToast('Сначала выберите поставщика кнопкой «Поставщики», затем загрузите его файл.', 'warn');
      $('fileInput').value = '';
      return;
    }
    if (!name.toLowerCase().endsWith('.xlsx')) {
      showToast('Поддерживаются только файлы .xlsx', 'error');
      return;
    }
    state.lastFile = file;

    try {
      setBusy(true);
      if (!state.templateLoaded) {
        try { await loadTemplate(); }
        catch (templateError) { showToast('Не удалось загрузить сохранённый шаблон: ' + templateError.message, 'error'); }
      }
      await flushConfigSave({ silent: true });
      $('fileBadge').innerHTML = '<strong>Файл:</strong> ' + escapeHtml(name) + ' <span class="muted">(загрузка...)</span>';

      const form = new FormData();
      form.append('file', file);
      const supplierName = String(state.importSettingsSupplier || state.config?.selected_supplier || '').trim();
      if (supplierName) form.append('supplier_name', supplierName);
      const headerRow = getHeaderRow();
      form.append('header_row', String(headerRow));
      const sheet = getSelectedSheet();
      if (sheet && isReinspect) form.append('sheet_name', sheet);

      const res = await api('/api/inspect', { method: 'POST', body: form });
      state.sourceToken = res.source_token;
      state.inspect = res.result;
      state.inspectSupplier = supplierName;
      state.templatePreview = false;
      updateTemplateToolbar();
      state.categoryFilter = '';
      state.importerFilter = '';
      state.noveltyOnly = false;
      state.categorySelected = '';
      state.categoryPopoverMode = 'filter';
      state.categoryPopoverFilterKey = 'parentid_name1';
      state.categoryEditingRow = null;
      state.categoryOverrides = {};
      state.subcategoryOverrides = {};
      state.columnFilters = {};
      state.minimumQuantityOverrides = {};
      state.categoryOptions = [];
      state.categoryOptionsKey = '';
      state.categoryOptionsLoading = false;
      state.categoryRequest++;
      applyInspectResult(res.result);
      renderConfig();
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
    const tableWrap = $('dataTableWrap');
    if (tableWrap) tableWrap.scrollTop = 0;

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
    state.compositeMapping = {};
    (result.mapping || []).forEach(m => {
      const index = (m.source_index !== undefined && m.source_index !== null) ? m.source_index : -1;
      state.mapping[m.target_key] = index;
      if (m.target_key === 'description_short' || m.target_key === 'description') {
        state.compositeMapping[m.target_key] = Array.isArray(m.source_indices)
          ? m.source_indices.map(Number).filter(value => Number.isInteger(value) && value >= 0)
          : (index >= 0 ? [index] : []);
      }
    });

    renderDataTable();
    autoFillMarkupPercent();
  }

  // When the loaded file has both wholesale and retail prices, the markup percent is worked
  // out from them (the most common value in the preview rows) and shown in the supplier's
  // «Наценка» field. A percent the user already typed is kept.
  function autoFillMarkupPercent() {
    if (!state.config || !state.inspect) return;
    const selected = String(state.config.selected_supplier || '').trim();
    if (!selected) return;
    const toNumber = (value) => {
      const cleaned = String(value ?? '').replace(/[\s\u00a0]/g, '').replace(',', '.');
      return /^\d+(?:\.\d+)?$/.test(cleaned) ? Number(cleaned) : NaN;
    };
    const counts = new Map();
    (state.inspect?.source?.preview_rows || []).forEach((row, previewIndex) => {
      const rowNumber = getSourceRowNumber(previewIndex);
      const retail = toNumber(getPreviewColumnValue(row, rowNumber, 'price'));
      const wholesale = toNumber(getPreviewColumnValue(row, rowNumber, 'price_wholesale'));
      if (!(retail > 0) || !(wholesale > 0)) return;
      const percent = Math.round((retail / wholesale - 1) * 100);
      if (percent < 0) return;
      counts.set(percent, (counts.get(percent) || 0) + 1);
    });
    let best = null;
    counts.forEach((count, percent) => {
      if (best === null || count > counts.get(best)) best = percent;
    });
    if (best === null) return;
    const allRules = state.config.supplier_settings || (state.config.supplier_settings = {});
    const key = Object.keys(allRules).find((name) => name.trim().toLowerCase() === selected.toLowerCase()) || selected;
    const rules = allRules[key] || (allRules[key] = {});
    if (String(rules.markup_percent || '').trim()) return;
    rules.markup_percent = String(best);
    markConfigDirty();
    renderSupplierSettings();
  }

  async function doConvert() {
    if (!state.sourceToken) {
      showToast('Сначала загрузите исходный файл', 'error');
      return;
    }
    const activeSupplier = String(state.config?.selected_supplier || '').trim();
    if (state.inspectSupplier && activeSupplier && state.inspectSupplier.toLowerCase() !== activeSupplier.toLowerCase()) {
      showToast('Файл настроен для поставщика «' + state.inspectSupplier + '». Выберите его активным или загрузите файл заново.', 'error');
      return;
    }
    try {
      setBusy(true);
      $('btnSave').disabled = true;

      // Ensure current edits are saved before conversion.
      await flushConfigSave({ silent: true });
      const templateSaved = await saveTemplate(false);
      if (!templateSaved && state.templateDirty) {
        throw new Error('Сначала сохраните изменения шаблона, указав поставщика и дату.');
      }
      if (!String(state.config?.settings?.output_directory || '').trim()) {
        throw new Error('Сначала выберите папку в разделе «Путь сохранения».');
      }

      const payload = {
        source_token: state.sourceToken,
        header_row: getHeaderRow(),
        sheet_name: getSelectedSheet(),
        mapping: state.mapping,
        composite_mapping: state.compositeMapping,
        category_overrides: state.categoryOverrides,
        subcategory_overrides: state.subcategoryOverrides,
        minimum_quantity_overrides: state.minimumQuantityOverrides,
        template_mode: state.templateItems.length > 0,
      };

      const res = await api('/api/convert', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });

      state.lastOutputId = res.download_id || null;
      $('btnSaveToEmail').disabled = !state.lastOutputId;

      const r = res.result;
      const saveDescription = 'Сохранён в: ' + res.saved_path;
      showToast('Готово. ' + saveDescription + ' (' + (res.file_name || 'result.xlsx') + '; строк: ' + r.rows_converted + ')', 'success');
      const statusBottom = document.getElementById('statusBottom');
      if (statusBottom) statusBottom.textContent = 'Файл сохранён: ' + res.saved_path + '. Строк: ' + r.rows_converted + ', столбцов: ' + r.columns_mapped + '/' + r.columns_total + '.';
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setBusy(false);
      $('btnSave').disabled = !state.sourceToken;
    }
  }

  // ---------- Remember supplier-specific exact column mappings ----------
  async function rememberCurrentMappingsAsRules() {
    if (!state.inspect || !state.config) {
      showToast('Сначала загрузите файл', 'error');
      return;
    }
    const supplier = String(state.importSettingsSupplier || state.config.selected_supplier || '').trim();
    if (!supplier) {
      showToast('Сначала добавьте и выберите поставщика', 'error');
      return;
    }

    const sourceCols = state.inspect.source.columns || [];
    const profile = getSupplierImportProfile(supplier, true);
    profile.columns = profile.columns || {};
    profile.header_row = Number(state.inspect.source.header_row) || 1;
    profile.sheet_name = String(state.inspect.source.sheet_name || '');
    state.config.columns.forEach((column) => {
      const indices = Array.isArray(state.compositeMapping[column.key])
        ? state.compositeMapping[column.key]
        : (Number(state.mapping[column.key]) >= 0 ? [Number(state.mapping[column.key])] : []);
      profile.columns[column.key] = indices.map((index) => {
        const source = sourceCols.find((item) => Number(item.index) === Number(index));
        return { index: Number(index), header: String(source?.header || '') };
      });
    });
    markConfigDirty();
    renderConfig();
    showToast('Точное сопоставление сохранено для «' + supplier + '».', 'success');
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
      const saved = await saveTemplate(false);
      if (!saved && state.templateDirty) {
        showToast('Шаблон не сохранён. Выберите поставщика и сохраните шаблон перед выходом.', 'error');
        return;
      }
    } catch (err) {
      showToast('Не удалось сохранить шаблон. Программа не остановлена: ' + err.message, 'error');
      return;
    }
    try {
      await api('/api/shutdown', { method: 'POST' });
    } catch (e) {
      // server may already be down
    }
    try { window.close(); } catch (_) {}
    try { window.open('', '_self'); window.close(); } catch (_) {}
    // No extra "stopped" screen: if close is blocked, the server is already stopping.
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
    initSupplierPickerControls();
    initTemplateControls();
    initSettingsDropdown();
    initMailControls();
    initCategoryPopover();
    initCategoryRows();
    initImportMulti();
    initStockPopup();
    initColumnFilterPanel();
    initTemplateColumnsPopup();
    initSupplierRows();
    initSupplierImportDialog();
    initDataTableInteractions();
    initSettingsMenu();
    initSettingsSaveWindowBridge();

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
    window.addEventListener('resize', () => {
      syncHeaderStickyTops();
      renderVisibleTableRows(true);
    });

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
    try {
      await loadMailSettings();
    } catch (err) {
      setStatusMessage('mailSettingsStatus', 'Не удалось загрузить настройки почты: ' + err.message, 'error');
    }
    try {
      await loadTemplate();
    } catch (err) {
      showToast('Не удалось загрузить сохранённый шаблон: ' + err.message, 'error');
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
