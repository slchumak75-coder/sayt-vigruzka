package main

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"embed"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TargetColumn.ID — постоянный номер поля в формате выгрузки. Порядок вывода
// можно менять отдельно, не теряя стабильные номера и правила сопоставления.
type TargetColumn struct {
	ID      int      `json:"id"`
	Code    string   `json:"code"`
	Title   string   `json:"title"`
	Aliases []string `json:"aliases"`
	Order   int      `json:"order"`
}

type Workbook struct {
	Rows [][]string
}

type Upload struct {
	Book   *Workbook
	Name   string
	Expiry time.Time
}

type App struct {
	mu      sync.Mutex
	uploads map[string]Upload
	config  string
}

type ConvertRequest struct {
	Token      string     `json:"token"`
	HeaderRow  int        `json:"headerRow"`
	Mapping    []int      `json:"mapping"` // for each target column, 1-based source column; zero = unmapped
	Order      []int      `json:"order"`   // target IDs in output order
	SaveConfig bool       `json:"saveConfig"`
	Aliases    [][]string `json:"aliases"`
}

type MappingConfig struct {
	Aliases [][]string `json:"aliases"`
	Order   []int      `json:"order"`
}

//go:embed web
var webAssets embed.FS

var targetColumns = []TargetColumn{
	{1, "parentid_name1", "Название категории", []string{"parentid_name1", "название категории", "категория", "группа", "раздел", "category"}, 1},
	{2, "name", "Наименование", []string{"name", "наименование", "название товара", "название", "товар", "номенклатура", "product name"}, 2},
	{3, "vendor_code", "Артикул", []string{"vendor_code", "артикул", "код товара", "код", "sku", "article", "vendor code"}, 3},
	{4, "brand", "Бренд", []string{"brand", "бренд", "торговая марка", "марка"}, 4},
	{5, "price", "Розничная цена", []string{"price", "цена", "розничная цена", "розница", "цена розничная"}, 5},
	{6, "price_recommended", "Рекомендованная цена", []string{"price_recommended", "рекомендованная цена", "рекомендованая цена", "ррц", "рекоменд. цена"}, 6},
	{7, "price_wholesale", "Оптовая цена", []string{"price_wholesale", "оптовая цена", "цена оптовая", "опт"}, 7},
	{8, "warehouse_all", "Остаток товара в днях", []string{"warehouse_all", "остаток товара в днях", "остаток", "наличие", "склад", "количество на складе", "stock"}, 8},
	{9, "delivery", "Дата ближайшей поставки", []string{"delivery", "дата ближайшей поставки", "поставка", "дата поставки"}, 9},
	{10, "barcode", "Штрихкод", []string{"barcode", "штрихкод", "штрих-код", "ean", "код ean"}, 10},
	{11, "country", "Страна изготовитель", []string{"country", "страна изготовитель", "страна производитель", "страна", "страна производства"}, 11},
	{12, "description_short", "Краткая характеристика", []string{"description_short", "краткая характеристика", "краткое описание", "характеристика", "кратко"}, 12},
	{13, "description", "Полная характеристика", []string{"description", "полная характеристика", "описание", "полное описание", "состав", "характеристики"}, 13},
	{14, "prop_warranty", "Срок гарантии в месяцах", []string{"prop_warranty", "срок гарантии в месяцах", "гарантия", "срок гарантии"}, 14},
	{15, "prop_quantity_min", "Минимальное количество для продажи", []string{"prop_quantity_min", "минимальное количество для продажи", "минимальный заказ", "кратность продажи", "минимальное количество"}, 15},
	{16, "prop_length", "Длина товара в метрах", []string{"prop_length", "длина товара в метрах", "длина", "длина м"}, 16},
	{17, "prop_width", "Ширина товара в метрах", []string{"prop_width", "ширина товара в метрах", "ширина", "ширина м"}, 17},
	{18, "prop_height", "Высота товара в метрах", []string{"prop_height", "высота товара в метрах", "высота", "высота м"}, 18},
	{19, "prop_weight_gross", "Вес брутто в кг", []string{"prop_weight_gross", "вес брутто в кг", "вес брутто", "вес", "масса", "вес кг"}, 19},
	{20, "prop_unit", "Единица измерения", []string{"prop_unit", "единица измерения", "ед. изм.", "единица", "unit"}, 20},
	{21, "prop_manufacturer", "Производитель", []string{"prop_manufacturer", "производитель", "изготовитель", "manufacturer"}, 21},
	{22, "prop_importer", "Импортер", []string{"prop_importer", "импортер", "импортёр", "импортер товара"}, 22},
	{23, "prop_promo_price", "Акционная цена", []string{"prop_promo_price", "акционная цена", "цена по акции", "цена акции", "промо цена"}, 23},
	{24, "prop_promo_date_finish", "Дата окончания акции", []string{"prop_promo_date_finish", "дата окончания акции", "окончание акции", "срок акции"}, 24},
	{25, "media_img", "Ссылка на картинку", []string{"media_img", "ссылка на картинку", "изображение", "фото", "картинка", "image", "url изображения"}, 25},
	{26, "media_video", "Ссылка на видео", []string{"media_video", "ссылка на видео", "видео", "video"}, 26},
}

func main() {
	cfg, err := os.UserConfigDir()
	if err != nil { log.Fatal(err) }
	app := &App{uploads: make(map[string]Upload), config: filepath.Join(cfg, "SaytVigruzka", "mapping.json")}
	mux := http.NewServeMux()
	webFS, err := fs.Sub(webAssets, "web")
	if err != nil { log.Fatal(err) }
	mux.Handle("/", http.FileServer(http.FS(webFS)))
	mux.HandleFunc("/api/columns", app.handleColumns)
	mux.HandleFunc("/api/config", app.handleConfig)
	mux.HandleFunc("/api/upload", app.handleUpload)
	mux.HandleFunc("/api/convert", app.handleConvert)
	server := &http.Server{Handler: mux}
	mux.HandleFunc("/api/exit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed); return }
		writeJSON(w, map[string]bool{"ok": true})
		go func() { time.Sleep(150 * time.Millisecond); _ = server.Close() }()
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { log.Fatal(err) }
	url := "http://" + listener.Addr().String()
	go func() {
		if runtime.GOOS == "windows" { _ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start() } else if runtime.GOOS == "darwin" { _ = exec.Command("open", url).Start() } else { _ = exec.Command("xdg-open", url).Start() }
	}()
	log.Printf("Веб-интерфейс запущен: %s", url)
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) { log.Fatal(err) }
}

func (a *App) handleColumns(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, targetColumns)
}

func (a *App) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		stored := MappingConfig{}
		b, err := os.ReadFile(a.config)
		if err == nil { _ = json.Unmarshal(b, &stored) }
		if len(stored.Aliases) != len(targetColumns) { stored.Aliases = nil }
		if len(stored.Order) != len(targetColumns) { stored.Order = make([]int, len(targetColumns)); for i := range stored.Order { stored.Order[i] = i+1 } }
		writeJSON(w, stored)
		return
	}
	if r.Method != http.MethodPut { http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed); return }
	var req MappingConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || len(req.Aliases) != len(targetColumns) { http.Error(w, "Некорректные правила", http.StatusBadRequest); return }
	if len(req.Order) != len(targetColumns) { req.Order = make([]int, len(targetColumns)); for i := range req.Order { req.Order[i] = i+1 } }
	if _, err := validOrder(req.Order); err != nil { http.Error(w, err.Error(), http.StatusBadRequest); return }
	if err := os.MkdirAll(filepath.Dir(a.config), 0755); err != nil { http.Error(w, err.Error(), 500); return }
	b, _ := json.MarshalIndent(req, "", "  ")
	if err := os.WriteFile(a.config, b, 0644); err != nil { http.Error(w, err.Error(), 500); return }
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *App) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost { http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed); return }
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	if err := r.ParseMultipartForm(64 << 20); err != nil { http.Error(w, "Не удалось принять файл (лимит 64 МБ)", 400); return }
	if r.MultipartForm != nil { defer r.MultipartForm.RemoveAll() }
	f, header, err := r.FormFile("file")
	if err != nil { http.Error(w, "Выберите файл Excel .xlsx", 400); return }
	defer f.Close()
	if !strings.EqualFold(filepath.Ext(header.Filename), ".xlsx") { http.Error(w, "Пока поддерживается формат .xlsx. Файлы .xls сначала сохраните как .xlsx в Excel.", 400); return }
	data, err := io.ReadAll(io.LimitReader(f, 64<<20))
	if err != nil { http.Error(w, "Ошибка чтения файла", 400); return }
	book, err := readXLSX(data)
	if err != nil { http.Error(w, "Не удалось прочитать Excel: "+err.Error(), 400); return }
	if len(book.Rows) == 0 { http.Error(w, "В книге не найдены строки", 400); return }
	token := make([]byte, 16); if _, err = rand.Read(token); err != nil { http.Error(w, "Не удалось подготовить файл", 500); return }
	id := hex.EncodeToString(token)
	a.mu.Lock(); a.uploads[id] = Upload{book, filepath.Base(header.Filename), time.Now().Add(2*time.Hour)}
	for k, v := range a.uploads { if time.Now().After(v.Expiry) { delete(a.uploads, k) } }; a.mu.Unlock()
	writeJSON(w, map[string]any{"token": id, "name": filepath.Base(header.Filename), "rows": len(book.Rows), "preview": previewRows(book.Rows, 100)})
}

func (a *App) handleConvert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost { http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed); return }
	var req ConvertRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil { http.Error(w, "Некорректные параметры", 400); return }
	a.mu.Lock(); upload, ok := a.uploads[req.Token]; a.mu.Unlock()
	if !ok || time.Now().After(upload.Expiry) { http.Error(w, "Файл больше не доступен — загрузите его заново", 400); return }
	if req.HeaderRow < 1 || req.HeaderRow > len(upload.Book.Rows) { http.Error(w, "Номер строки заголовков вне диапазона", 400); return }
	if len(req.Mapping) != len(targetColumns) { http.Error(w, "Не заданы соответствия столбцов", 400); return }
	order, err := validOrder(req.Order)
	if err != nil { http.Error(w, err.Error(), 400); return }
	if req.SaveConfig && len(req.Aliases) == len(targetColumns) {
		if err := os.MkdirAll(filepath.Dir(a.config), 0755); err == nil { b, _ := json.MarshalIndent(MappingConfig{Aliases: req.Aliases, Order: order}, "", "  "); _ = os.WriteFile(a.config, b, 0644) }
	}
	out := make([][]string, 0, len(upload.Book.Rows)-req.HeaderRow+1)
	outHeader := make([]string, len(order))
	for j, id := range order { outHeader[j] = targetColumns[id-1].Code }
	out = append(out, outHeader)
	for _, src := range upload.Book.Rows[req.HeaderRow:] {
		if isSchemaNoteRow(src) { continue }
		target := make([]string, len(order)); nonempty := false
		for j, id := range order {
			sourceCol := req.Mapping[id-1]
			if sourceCol > 0 && sourceCol <= len(src) { target[j] = src[sourceCol-1]; if strings.TrimSpace(target[j]) != "" { nonempty = true } }
		}
		// Не добавляем полностью пустые записи.
		if nonempty { out = append(out, target) }
	}
	data, err := writeXLSX(out)
	if err != nil { http.Error(w, "Ошибка формирования XLSX: "+err.Error(), 500); return }
	filename := strings.TrimSuffix(upload.Name, filepath.Ext(upload.Name)) + "_для_сайта.xlsx"
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+urlPathEscape(filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

// Эталонный лист содержит внизу справочник «код поля → пояснение». Не выдаём эти
// пояснения за товары, если пользователь конвертирует сам эталонный файл.
func isSchemaNoteRow(row []string) bool {
	codes := make(map[string]bool, len(targetColumns))
	titles := make(map[string]bool, len(targetColumns))
	for _, col := range targetColumns { codes[strings.TrimSpace(col.Code)] = true; titles[strings.TrimSpace(col.Title)] = true }
	// В пояснении эталона есть опечатка в слове «Рекомендованная».
	titles["Рекомендованая цена"] = true
	hasCode, hasTitle := false, false
	for _, value := range row { value = strings.TrimSpace(value); if codes[value] { hasCode = true }; if titles[value] { hasTitle = true } }
	return hasCode && hasTitle
}

func validOrder(order []int) ([]int, error) {
	if len(order) == 0 { result := make([]int, len(targetColumns)); for i := range result { result[i] = i+1 }; return result, nil }
	if len(order) != len(targetColumns) { return nil, errors.New("Порядок должен содержать все 26 номеров") }
	seen := make(map[int]bool)
	for _, id := range order { if id < 1 || id > len(targetColumns) || seen[id] { return nil, errors.New("Порядок содержит повторный или неверный номер поля") }; seen[id] = true }
	return order, nil
}

func previewRows(rows [][]string, max int) [][]string { if len(rows) > max { rows = rows[:max] }; return rows }
func writeJSON(w http.ResponseWriter, v any) { w.Header().Set("Content-Type", "application/json; charset=utf-8"); _ = json.NewEncoder(w).Encode(v) }
func urlPathEscape(s string) string { // RFC 5987 UTF-8 filename encoding
	const hexChars = "0123456789ABCDEF"; var b strings.Builder
	for _, c := range []byte(s) { if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("!#$&+-.^_`|~", rune(c)) { b.WriteByte(c) } else { b.WriteByte('%'); b.WriteByte(hexChars[c>>4]); b.WriteByte(hexChars[c&15]) } }
	return b.String()
}

// XLSX reader intentionally uses only Go's standard library so builds are
// reproducible without native libraries or third-party runtime dependencies.
type workbookXML struct { Sheets []struct { Name string `xml:"name,attr"`; RelID string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"` } `xml:"sheets>sheet"` }
type relationshipsXML struct { Relationships []struct { ID string `xml:"Id,attr"`; Target string `xml:"Target,attr"` } `xml:"Relationship"` }
type sharedStringsXML struct { Items []struct { Text string `xml:"t"`; Runs []struct { Text string `xml:"t"` } `xml:"r"` } `xml:"si"` }
type sheetXML struct { Rows []struct { Number int `xml:"r,attr"`; Cells []struct { Ref string `xml:"r,attr"`; Type string `xml:"t,attr"`; Value string `xml:"v"`; Inline struct { Text string `xml:"t"`; Runs []struct { Text string `xml:"t"` } `xml:"r"` } `xml:"is"` } `xml:"c"` } `xml:"sheetData>row"` }

func readXLSX(data []byte) (*Workbook, error) {
	zr, err := zip.NewReader(strings.NewReader(string(data)), int64(len(data)))
	if err != nil { return nil, err }
	files := make(map[string]*zip.File); for _, f := range zr.File { files[path.Clean(f.Name)] = f }
	read := func(name string) ([]byte, error) { f := files[path.Clean(name)]; if f == nil { return nil, fmt.Errorf("отсутствует %s", name) }; rc, e := f.Open(); if e != nil { return nil, e }; defer rc.Close(); return io.ReadAll(io.LimitReader(rc, 128<<20)) }
	wbData, err := read("xl/workbook.xml"); if err != nil { return nil, err }
	var wb workbookXML; if err = xml.Unmarshal(wbData, &wb); err != nil { return nil, err }; if len(wb.Sheets) == 0 { return nil, errors.New("листов нет") }
	relData, err := read("xl/_rels/workbook.xml.rels"); if err != nil { return nil, err }
	var rels relationshipsXML; if err = xml.Unmarshal(relData, &rels); err != nil { return nil, err }
	target := ""; for _, rel := range rels.Relationships { if rel.ID == wb.Sheets[0].RelID { target = rel.Target; break } }; if target == "" { return nil, errors.New("не найден первый лист") }
	sheetPath := path.Clean(path.Join("xl", target)); if strings.HasPrefix(target, "/") { sheetPath = strings.TrimPrefix(path.Clean(target), "/") }
	shared := []string{}
	if b, e := read("xl/sharedStrings.xml"); e == nil { var ss sharedStringsXML; if xml.Unmarshal(b, &ss) == nil { for _, item := range ss.Items { text := item.Text; for _, run := range item.Runs { text += run.Text }; shared = append(shared, text) } } }
	sheetData, err := read(sheetPath); if err != nil { return nil, err }
	var sheet sheetXML; if err = xml.Unmarshal(sheetData, &sheet); err != nil { return nil, err }
	rows := make([][]string, 0, len(sheet.Rows))
	for _, row := range sheet.Rows {
		rowNumber := row.Number
		if rowNumber <= 0 { rowNumber = len(rows) + 1 }
		if rowNumber > 1048576 { return nil, errors.New("недопустимо много строк") }
		for len(rows) < rowNumber-1 { rows = append(rows, []string{}) }
		max := 0; indices := make([]int, len(row.Cells)); for i, c := range row.Cells { indices[i] = columnIndex(c.Ref); if indices[i] > max { max = indices[i] } }
		if max > 16384 { return nil, errors.New("недопустимо много столбцов") }
		values := make([]string, max)
		for i, c := range row.Cells { col := indices[i]; if col == 0 { continue }; value := c.Value
			switch c.Type { case "s": n, e := strconv.Atoi(value); if e == nil && n >= 0 && n < len(shared) { value = shared[n] } else { value = "" }; case "inlineStr": value = c.Inline.Text; for _, run := range c.Inline.Runs { value += run.Text }; case "b": if value == "1" { value = "TRUE" } else { value = "FALSE" } }
			values[col-1] = strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
		}
		rows = append(rows, values)
	}
	return &Workbook{Rows: rows}, nil
}

func columnIndex(ref string) int { n := 0; for _, r := range ref { if r >= 'A' && r <= 'Z' { n = n*26 + int(r-'A'+1) } else if r >= 'a' && r <= 'z' { n = n*26 + int(r-'a'+1) } else { break } }; return n }

func writeXLSX(rows [][]string) ([]byte, error) {
	var buf strings.Builder; zw := zip.NewWriter(&buf)
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Для сайта" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
	}
	for name, text := range files { w, err := zw.Create(name); if err != nil { return nil, err }; if _, err = io.WriteString(w, text); err != nil { return nil, err } }
	f, err := zw.Create("xl/worksheets/sheet1.xml"); if err != nil { return nil, err }
	if _, err = io.WriteString(f, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`); err != nil { return nil, err }
	for ri, row := range rows { if ri >= 1048576 { break }; if _, err = io.WriteString(f, fmt.Sprintf(`<row r="%d">`, ri+1)); err != nil { return nil, err }
		for ci, value := range row { if ci >= 16384 { break }; ref := columnName(ci+1)+strconv.Itoa(ri+1); if _, err = io.WriteString(f, `<c r="`+ref+`" t="inlineStr"><is><t xml:space="preserve">`); err != nil { return nil, err }; if err = xml.EscapeText(f, []byte(value)); err != nil { return nil, err }; if _, err = io.WriteString(f, `</t></is></c>`); err != nil { return nil, err } }
		if _, err = io.WriteString(f, `</row>`); err != nil { return nil, err }
	}
	if _, err = io.WriteString(f, `</sheetData></worksheet>`); err != nil { return nil, err }
	if err = zw.Close(); err != nil { return nil, err }; return []byte(buf.String()), nil
}
func columnName(n int) string { var b []byte; for n > 0 { n--; b = append([]byte{byte('A'+n%26)}, b...); n /= 26 }; return string(b) }

func init() { sort.Slice(targetColumns, func(i, j int) bool { return targetColumns[i].ID < targetColumns[j].ID }) }
