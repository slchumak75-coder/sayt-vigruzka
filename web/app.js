const $ = (s) => document.querySelector(s);
let columns = [], aliases = [], token = '', fileName = '', preview = [], rowCount = 0, sourceHeaders = [], mapping = [], order = [];
const fileInput = $('#file'), dropzone = $('#dropzone');

async function api(url, options) {
  const response = await fetch(url, options);
  if (!response.ok) throw new Error((await response.text()) || 'Не удалось выполнить запрос');
  return response;
}
async function initialize() {
  const [columnResponse, configResponse] = await Promise.all([api('/api/columns'), api('/api/config')]);
  columns = await columnResponse.json();
  const cfg = await configResponse.json();
  aliases = columns.map((col, i) => cfg.aliases?.length === columns.length ? cfg.aliases[i] : col.aliases);
  mapping = columns.map(() => 0);
  order = columns.map(col => cfg.order?.length === columns.length && cfg.order.includes(col.id) ? cfg.order.indexOf(col.id) + 1 : col.id);
}
function showError(text) { const el = $('#error'); el.textContent = text; el.classList.remove('hidden'); }
function hideError() { $('#error').classList.add('hidden'); }
function colName(n) { let s=''; for(;n;n=Math.floor((n-1)/26)) s=String.fromCharCode(65+(n-1)%26)+s; return s; }
function norm(s) { return String(s || '').toLowerCase().trim().replace(/[ё]/g,'е').replace(/[\s_\-.,:;()\[\]"'№/\\]+/g,''); }
function getMaxColumns(rows) { return Math.max(1, ...rows.map(row => row.length)); }
function setHeaders(rowNum) {
  const row = preview[rowNum - 1] || [];
  const max = getMaxColumns(preview);
  sourceHeaders = Array.from({length:max}, (_, i) => String(row[i] || '').trim());
  mapping = columns.map(() => 0);
  autoMap(false);
  renderMappings(); renderPreview(rowNum);
}
function autoMap(render = true) {
  const used = new Set();
  mapping = columns.map((col, i) => {
    const current = mapping[i];
    if (current > 0 && current <= sourceHeaders.length) { used.add(current); return current; }
    const candidates = (aliases[i] || []).map(norm).filter(Boolean);
    let found = sourceHeaders.findIndex((h, j) => !used.has(j + 1) && h && candidates.includes(norm(h)));
    if (found < 0) found = sourceHeaders.findIndex((h, j) => !used.has(j + 1) && h && norm(h) === norm(col.code));
    if (found >= 0) { used.add(found + 1); return found + 1; }
    return 0;
  });
  if (render) renderMappings();
}
function renderMappings() {
  const list = $('#mapping-list'); list.innerHTML = '';
  columns.forEach((col, i) => {
    const row = document.createElement('div'); row.className = 'mapping-row';
    const id = document.createElement('div'); id.className = 'field-id'; id.textContent = String(col.id).padStart(2,'0');
    const name = document.createElement('div'); name.className = 'field-name'; name.textContent = col.title; const code = document.createElement('span'); code.className = 'field-code'; code.textContent = col.code; name.append(code);
    const alias = document.createElement('input'); alias.className = 'alias-input'; alias.value = (aliases[i] || []).join(', '); alias.title = 'Синонимы через запятую. Используются при автосопоставлении.'; alias.setAttribute('aria-label',`Синонимы для ${col.title}`);
    alias.addEventListener('change', () => { aliases[i] = alias.value.split(',').map(x=>x.trim()).filter(Boolean); });
    const select = document.createElement('select'); select.className = 'source-select'; select.setAttribute('aria-label',`Исходный столбец для ${col.title}`);
    const none = new Option('— не сопоставлен —', '0'); select.add(none);
    for (let j=0;j<sourceHeaders.length;j++) {
      const header = sourceHeaders[j] || '(пустой заголовок)';
      const sample = preview.slice($('#header-row').valueAsNumber || 1, ($('#header-row').valueAsNumber || 1)+2).map(r=>r[j]||'').find(Boolean) || '';
      const opt = new Option(`${colName(j+1)} · ${header}${sample ? '  —  '+sample.slice(0,32) : ''}`, String(j+1)); select.add(opt);
    }
    select.value = String(mapping[i] || 0); if (mapping[i]) select.classList.add('mapped');
    select.addEventListener('change', () => {
      mapping[i] = Number(select.value); select.classList.toggle('mapped', !!mapping[i]);
      const chosenHeader = sourceHeaders[mapping[i]-1];
      if (chosenHeader && !(aliases[i] || []).some(value => norm(value) === norm(chosenHeader))) { aliases[i] = [...(aliases[i] || []), chosenHeader]; alias.value = aliases[i].join(', '); }
      updateCount();
    });
    const orderInput = document.createElement('input'); orderInput.className='order-input'; orderInput.type='number'; orderInput.min='1'; orderInput.max='26'; orderInput.value=String(order[i] || col.id); orderInput.title='Позиция столбца в выходном файле'; orderInput.setAttribute('aria-label',`Номер столбца в выгрузке для ${col.title}`);
    orderInput.addEventListener('change',()=>{order[i]=Number(orderInput.value);});
    row.append(id,name,alias,select,orderInput); list.append(row);
  });
  updateCount();
}
function updateCount() { $('#mapping-count').textContent=`${mapping.filter(Boolean).length} из ${columns.length}`; }
function renderPreview(headerRow) {
  const table=$('#preview-table'); table.innerHTML=''; const max=getMaxColumns(preview);
  const thead=document.createElement('thead'), hrow=document.createElement('tr');
  for(let j=0;j<max;j++){const th=document.createElement('th');th.textContent=`${colName(j+1)} · ${sourceHeaders[j]||'(пусто)'}`;hrow.append(th);} thead.append(hrow);table.append(thead);
  const tbody=document.createElement('tbody');
  const rows=preview.slice(Math.max(0,headerRow-1), Math.max(0,headerRow-1)+5);
  rows.forEach(row=>{const tr=document.createElement('tr');for(let j=0;j<max;j++){const td=document.createElement('td');td.textContent=row[j]||'';td.title=row[j]||'';tr.append(td);}tbody.append(tr);});table.append(tbody);
  $('#preview-section').classList.remove('hidden');
}
async function uploadFile(file) {
  hideError(); if(!file) return;
  if(!file.name.toLowerCase().endsWith('.xlsx')) { showError('Выберите файл .xlsx. Формат старого Excel .xls пока не поддерживается.'); return; }
  const form=new FormData();form.append('file',file);
  $('#file-info').textContent='Читаем таблицу…';$('#file-info').classList.remove('hidden');
  try {
    const response=await api('/api/upload',{method:'POST',body:form});const data=await response.json();
    token=data.token;fileName=data.name;preview=data.preview;rowCount=data.rows;
    $('#file-info').textContent=`✓ ${fileName} · ${rowCount.toLocaleString('ru-RU')} строк`;
    const select=$('#header-row');select.innerHTML='';
    const rowsToShow=Math.min(preview.length,Math.max(1,Math.min(100,rowCount)));
    for(let i=1;i<=rowsToShow;i++){const first=(preview[i-1]||[]).find(x=>String(x).trim())||'';select.add(new Option(`Строка ${i}${first ? ` — ${first.slice(0,55)}`:''}`,String(i)));}
    $('#header-control').classList.remove('hidden');$('#mapping-section').classList.remove('hidden');setHeaders(1);
  } catch(e) {showError(e.message);$('#file-info').classList.add('hidden');}
}
fileInput.addEventListener('change',e=>uploadFile(e.target.files[0]));
$('#header-row').addEventListener('change',e=>setHeaders(Number(e.target.value)));
$('#exit-app').addEventListener('click',async()=>{if(!confirm('Закрыть конвертер? Чтобы продолжить работу, запустите exe ещё раз.'))return;try{await api('/api/exit',{method:'POST'});document.body.innerHTML='<main style="font:16px Arial;padding:50px;color:#176b49">Программа закрыта. Это окно браузера можно закрыть.</main>';}catch(e){showError(e.message);}});
$('#auto-map').addEventListener('click',()=>{mapping=columns.map(()=>0);autoMap();});
function outputOrderIds() { const ids=Array(26); order.forEach((position,i)=>{ids[position-1]=i+1;}); return ids; }
$('#save-rules').addEventListener('click',async()=>{hideError();try{await api('/api/config',{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify({aliases,order:outputOrderIds()})});const b=$('#save-rules');b.textContent='✓ Правила сохранены';setTimeout(()=>b.textContent='Сохранить правила',1800);}catch(e){showError(e.message);}});
$('#convert').addEventListener('click',async()=>{
  hideError();const headerRow=Number($('#header-row').value);const pos=order.slice();
  if(pos.some(n=>!Number.isInteger(n)||n<1||n>26)||new Set(pos).size!==26){showError('В номерах столбцов выгрузки должны быть все уникальные значения от 1 до 26.');return;}
  const orderIds=outputOrderIds();
  const button=$('#convert');button.disabled=true;button.textContent='Формируем файл…';
  try{
    const response=await api('/api/convert',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({token,headerRow,mapping,order:orderIds,saveConfig:true,aliases})});
    const blob=await response.blob();const objectURL=URL.createObjectURL(blob);const a=document.createElement('a');a.href=objectURL;a.download=fileName.replace(/\.xlsx$/i,'')+'_для_сайта.xlsx';document.body.append(a);a.click();a.remove();URL.revokeObjectURL(objectURL);button.textContent='✓ Файл готов';setTimeout(()=>button.innerHTML='Сформировать .xlsx <span>→</span>',2200);
  }catch(e){showError(e.message);button.innerHTML='Сформировать .xlsx <span>→</span>';}
  finally{button.disabled=false;}
});
for(const ev of ['dragenter','dragover'])dropzone.addEventListener(ev,e=>{e.preventDefault();dropzone.classList.add('drag');});
for(const ev of ['dragleave','drop'])dropzone.addEventListener(ev,e=>{e.preventDefault();dropzone.classList.remove('drag');});
dropzone.addEventListener('drop',e=>uploadFile(e.dataTransfer.files[0]));
initialize().catch(e=>showError('Не удалось загрузить настройки: '+e.message));
