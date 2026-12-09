// Package convert выполняет конвертацию: читает исходный .xlsx,
// применяет профиль сопоставления (mapping) и пишет файл в формате
// выгрузки на сайт («ТД Комплект выгрузка сайт.xlsx»).
package convert

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/columns"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/mapping"
)

// maxFirstRows — сколько первых сырых строк отдавать в /api/parse,
// чтобы интерфейс мог выбрать строку заголовков.
const maxFirstRows = 15

// srcCell — ячейка источника: отформатированный текст + тип.
type srcCell struct {
	Text string
	Type excelize.CellType
}

// sheetData — прочитанный лист источника.
type sheetData struct {
	Headers  []string // шапка источника, длиной = Width (пустые добиты)
	Rows     [][]srcCell // только строки данных (без шапки)
	Width    int         // максимальное число столбцов в листе
	Sheet    string
	Raw      [][]string // первые строки листа целиком (для интерфейса)
	RowCount int        // число строк данных до фильтрации пустых значений
}

// ParseInfo — ответ /api/parse.
type ParseInfo struct {
	Sheets     []string             `json:"sheets"`
	Sheet      string               `json:"sheet"`
	FirstRows  [][]string           `json:"firstRows"`
	Headers    []string             `json:"headers"`
	Width      int                  `json:"width"`
	RowCount   int                  `json:"rowCount"`
	Resolution []mapping.Resolution `json:"resolution"`
	Warnings   []string             `json:"warnings"`
}

// Prepared — данные, готовые к записи в выходной файл.
type Prepared struct {
	Headers  []string // ключи целевых столбцов в порядке выгрузки
	Rows     [][]any  // значения; nil = не писать ячейку
	Warnings []string
	RowCount int // сколько строк данных будет записано
	Skipped  int // сколько строк опущено (в них не оказалось данных)
}

// PreviewResult — ответ /api/preview.
type PreviewResult struct {
	Headers  []string   `json:"headers"`
	Rows     [][]string `json:"rows"`
	RowCount int        `json:"rowCount"`
	Skipped  int        `json:"skipped"`
	Warnings []string   `json:"warnings"`
}

// ConvertResult — результат полной конвертации.
type ConvertResult struct {
	Buffer   *bytes.Buffer
	RowCount int
	Warnings []string
}

// Parse читает лист и возвращает информацию для интерфейса
// (листы, первые строки, шапку, результат сопоставления).
func Parse(f *excelize.File, m *mapping.Mapping) (*ParseInfo, error) {
	m.NormalizeFill()
	sd, err := readSheet(f, m)
	if err != nil {
		return nil, err
	}
	res := mapping.Resolve(sd.Headers, m)
	return &ParseInfo{
		Sheets:     f.GetSheetList(),
		Sheet:      sd.Sheet,
		FirstRows:  sd.Raw,
		Headers:    sd.Headers,
		Width:      sd.Width,
		RowCount:   len(sd.Rows),
		Resolution: res,
		Warnings:   mapping.Warnings(m, res, sd.Width),
	}, nil
}

// Prepare применяет сопоставление и готовит строки выходного файла.
func Prepare(f *excelize.File, m *mapping.Mapping) (*Prepared, error) {
	m.NormalizeFill()
	sd, err := readSheet(f, m)
	if err != nil {
		return nil, err
	}
	res := mapping.Resolve(sd.Headers, m)
	warnings := mapping.Warnings(m, res, sd.Width)

	p := &Prepared{Warnings: warnings}
	for _, cm := range m.Columns {
		if def := columns.ByID(cm.ID); def != nil {
			p.Headers = append(p.Headers, def.Key)
		}
	}

	for _, row := range sd.Rows {
		vals := make([]any, len(m.Columns))
		empty := true
		for i, cm := range m.Columns {
			var text string
			var ct excelize.CellType
			src := 0
			if i < len(res) {
				src = res[i].SourceIndex
			}
			if src >= 1 && src <= len(row) {
				text = row[src-1].Text
				ct = row[src-1].Type
			}
			def := columns.ByID(cm.ID)
			v, ok := cellValue(text, ct, cm, def, m.Options)
			if ok {
				vals[i] = v
				empty = false
			}
		}
		if empty {
			p.Skipped++
			continue
		}
		p.Rows = append(p.Rows, vals)
	}
	p.RowCount = len(p.Rows)
	if p.Skipped > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf(
			"строк без сопоставленных данных пропущено: %d", p.Skipped))
	}
	return p, nil
}

// Preview возвращает первые limit строк результата в виде текста.
func Preview(r io.Reader, m *mapping.Mapping, limit int) (*PreviewResult, error) {
	f, err := excelize.OpenReader(r)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть Excel-файл: %w", err)
	}
	defer f.Close()

	p, err := Prepare(f, m)
	if err != nil {
		return nil, err
	}
	out := &PreviewResult{
		Headers:  p.Headers,
		RowCount: p.RowCount,
		Skipped:  p.Skipped,
		Warnings: p.Warnings,
	}
	for i, row := range p.Rows {
		if i >= limit {
			break
		}
		line := make([]string, len(row))
		for j, v := range row {
			line[j] = display(v)
		}
		out.Rows = append(out.Rows, line)
	}
	return out, nil
}

// Convert выполняет полный цикл: чтение + сопоставление + запись .xlsx.
func Convert(r io.Reader, m *mapping.Mapping) (*ConvertResult, error) {
	f, err := excelize.OpenReader(r)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть Excel-файл: %w", err)
	}
	defer f.Close()

	p, err := Prepare(f, m)
	if err != nil {
		return nil, err
	}
	buf, err := WriteXLSX(p, m)
	if err != nil {
		return nil, err
	}
	return &ConvertResult{
		Buffer:   buf,
		RowCount: p.RowCount,
		Warnings: p.Warnings,
	}, nil
}

// WriteXLSX записывает подготовленные данные в книгу формата выгрузки:
//   - лист с именем из опций (по умолчанию «data»);
//   - строка 1 — ключи столбцов в порядке выгрузки;
//   - строки данных;
//   - при Options.Explanations — блок пояснений (ключ в столбце 18,
//     описание в столбце 20) через 3 пустые строки, как в шаблоне.
func WriteXLSX(p *Prepared, m *mapping.Mapping) (*bytes.Buffer, error) {
	target := m.Options.TargetSheet
	if target == "" {
		target = "data"
	}

	out := excelize.NewFile()
	if target != "Sheet1" {
		if _, err := out.NewSheet(target); err != nil {
			return nil, fmt.Errorf("не удалось создать лист %q: %w", target, err)
		}
		if err := out.DeleteSheet("Sheet1"); err != nil {
			return nil, err
		}
	}
	if idx, err := out.GetSheetIndex(target); err == nil && idx >= 0 {
		out.SetActiveSheet(idx)
	}

	// строка 1: ключи
	for i, key := range p.Headers {
		if err := setCell(out, target, i+1, 1, key); err != nil {
			return nil, err
		}
	}
	// строки данных (с 2-й)
	for r, row := range p.Rows {
		for c, v := range row {
			if v == nil {
				continue
			}
			if err := setCell(out, target, c+1, r+2, v); err != nil {
				return nil, err
			}
		}
	}
	// блок пояснений
	if m.Options.Explanations {
		// данные занимают строки 2..(len+1); далее3 пустые; пояснения с len+5
		start := len(p.Rows) + 5
		for i, cm := range m.Columns {
			def := columns.ByID(cm.ID)
			if def == nil {
				continue
			}
			if err := setCell(out, target, 18, start+i, def.Key); err != nil {
				return nil, err
			}
			if err := setCell(out, target, 20, start+i, def.Description); err != nil {
				return nil, err
			}
		}
	}

	buf, err := out.WriteToBuffer()
	if err != nil {
		return nil, fmt.Errorf("не удалось записать выходной файл: %w", err)
	}
	return buf, nil
}

func setCell(f *excelize.File, sheet string, col, row int, v any) error {
	addr, err := excelize.CoordinatesToCellName(col, row)
	if err != nil {
		return err
	}
	return f.SetCellValue(sheet, addr, v)
}

// readSheet читает лист по настройкам профиля и выделяет строки данных.
//
// Строки данных начинаются после Options.HeaderRow. Если StopAtEmptyRow,
// чтение прекращается на первой полностью пустой строке после первых
// данных — так из файла с блоком пояснений (как шаблон) лишнее не попадёт.
func readSheet(f *excelize.File, m *mapping.Mapping) (*sheetData, error) {
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("в файле нет листов")
	}
	sheet := m.Options.Sheet
	if sheet == "" {
		sheet = sheets[0]
	} else {
		found := ""
		for _, s := range sheets {
			if strings.EqualFold(s, sheet) {
				found = s
				break
			}
		}
		if found == "" {
			return nil, fmt.Errorf("лист %q не найден; в файле: %s",
				sheet, strings.Join(sheets, ", "))
		}
		sheet = found
	}

	rows, err := f.GetRows(sheet)
	if err != nil {
		return nil, fmt.Errorf("не удалось прочитать лист %q: %w", sheet, err)
	}
	headerRow := m.Options.HeaderRow
	if headerRow <= 0 {
		headerRow = 1
	}
	if headerRow > len(rows) {
		return nil, fmt.Errorf("строка заголовков %d не найдена: на листе %q строк всего %d",
			headerRow, sheet, len(rows))
	}

	width := 0
	for _, r := range rows {
		if len(r) > width {
			width = len(r)
		}
	}
	headers := make([]string, width)
	copy(headers, rows[headerRow-1])

	sd := &sheetData{
		Headers: headers,
		Width:   width,
		Sheet:   sheet,
	}
	if len(rows) > maxFirstRows {
		sd.Raw = append(sd.Raw, rows[:maxFirstRows]...)
	} else {
		sd.Raw = append(sd.Raw, rows...)
	}

	seenData := false
	for i := headerRow; i < len(rows); i++ {
		row := rows[i]
		if isBlankRow(row) {
			if m.Options.StopAtEmptyRow && seenData {
				break
			}
			continue
		}
		seenData = true

		cells := make([]srcCell, len(row))
		for j, txt := range row {
			ct := excelize.CellTypeUnset
			if txt != "" {
				if addr, err := excelize.CoordinatesToCellName(j+1, i+1); err == nil {
					if t, err := f.GetCellType(sheet, addr); err == nil {
						ct = t
					}
				}
				if ct == excelize.CellTypeUnset {
					// в OOXML у чисел атрибут t обычно отсутствует
					// (t по умолчанию = "n") — считаем ячейку числовой
					ct = excelize.CellTypeNumber
				}
			}
			cells[j] = srcCell{Text: txt, Type: ct}
		}
		sd.Rows = append(sd.Rows, cells)
	}
	sd.RowCount = len(sd.Rows)
	return sd, nil
}

func isBlankRow(row []string) bool {
	for _, c := range row {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

// cellValue превращает ячейку источника в значение выходного файла.
// Возвращает (значение, true) или (nil, false), если писать нечего.
func cellValue(text string, ct excelize.CellType, cm *mapping.ColumnMap,
	def *columns.Column, opt mapping.Options) (any, bool) {

	if text == "" {
		if cm.Default != "" {
			return cm.Default, true
		}
		return nil, false
	}
	asText := def != nil && def.AsText
	if cm.AsText != nil {
		asText = *cm.AsText
	}
	if asText {
		return text, true
	}
	if ct == excelize.CellTypeNumber {
		return convertNumber(text, opt)
	}
	// Текст и даты: если вся строка — дата, приводим к «YYYY-MM-DD».
	// Настоящие ячейки-даты сюда тоже попадают: excelize отдаёт их
	// уже отформатированным текстом («21.03.2027», «3/21/27 0:00»).
	if d, ok := parseDate(text); ok {
		return d, true
	}
	return text, true
}

// convertNumber обрабатывает числовые ячейки:
//   - целые → число Excel (но ≥16 знаков — текстом, ради точности);
//   - дробные при FractionAsText → текст с запятой: «213.30» → «213,30»
//     (исходная запись сохраняется; при Decimals≠auto — форматируется);
//   - иначе → число с плавающей точкой.
func convertNumber(text string, opt mapping.Options) (any, bool) {
	// ячейка-дата с числовым телом: excelize вернёт уже отформатированный
	// текст («21.03.2027», «3/21/27 0:00») — распознаём его по содержимому
	if d, ok := parseDate(text); ok {
		return d, true
	}
	if !strings.ContainsAny(text, ".eE") {
		if i, err := strconv.ParseInt(text, 10, 64); err == nil {
			if i >= 1e15 || i <= -1e15 {
				return text, true // слишком большое целое — текстом
			}
			return i, true
		}
		return text, true
	}
	if !opt.FractionAsText {
		if fv, err := strconv.ParseFloat(text, 64); err == nil {
			return fv, true
		}
		return text, true
	}
	if opt.Decimals != "" && opt.Decimals != "auto" {
		if n, err := strconv.Atoi(opt.Decimals); err == nil && n >= 0 && n <= 6 {
			if fv, err := strconv.ParseFloat(text, 64); err == nil {
				return strings.Replace(strconv.FormatFloat(fv, 'f', n, 64), ".", ",", 1), true
			}
		}
	}
	if strings.ContainsAny(text, "eE") {
		if fv, err := strconv.ParseFloat(text, 64); err == nil {
			return strings.Replace(strconv.FormatFloat(fv, 'f', -1, 64), ".", ",", 1), true
		}
	}
	return strings.Replace(text, ".", ",", 1), true
}

// dateLayouts — форматы дат, которые встречаются в выгрузках поставщиков
// и в сформатированных excelize ячейках-датах. Порядок важен: сначала
// однозначные (ISO, европейский), затем американские MM/DD и DD/MM.
var dateLayouts = []string{
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04",
	"2006-01-02",
	"02.01.2006 15:04:05",
	"02.01.2006 15:04",
	"02.01.2006",
	"2.1.2006 15:04:05",
	"2.1.2006",
	"2.1.06 15:04",
	"2.1.06",
	"01/02/2006 15:04:05",
	"01/02/2006 15:04",
	"01/02/2006",
	"02/01/2006 15:04:05",
	"02/01/2006",
	"1/2/2006 15:04:05",
	"1/2/2006 15:04",
	"1/2/2006",
	"1/2/06 15:04",
	"1/2/06",
	"01/02/06 15:04",
	"01/02/06",
	"02/01/06",
	"02.01.06 15:04",
	"02.01.06",
}

// parseDate приводит строку-дату к «2006-01-02» (или «2006-01-02 15:04:05»,
// если есть время). Возвращает false, если строка не является датой —
// тогда значение обрабатывается как обычный текст/число.
func parseDate(text string) (string, bool) {
	t := strings.TrimSpace(text)
	if len(t) < 6 {
		return "", false
	}
	for _, layout := range dateLayouts {
		if parsed, err := time.Parse(layout, t); err == nil {
			return formatParsedDate(parsed), true
		}
	}
	// запасной вариант: «D.M.Y», «M/D/Y», «Y-M-D» (+ опционально время),
	// покрывает форматы вида «5/3/26 0:00», которые time.Parse с
	// фиксированными layout не принимает
	return parseLooseDate(t)
}

func formatParsedDate(t time.Time) string {
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02 15:04:05")
}

// parseLooseDate разбирает строку «число[./-]число[./-]число [Ч:ММ[:СС]]».
// Разделитель задаёт формат: '.' → Д.М.Г (европейский), '/' → М/Д/Г
// (американский), '-' → Г-М-Д (ISO); год < 100 трактуется как 20xx.
func parseLooseDate(t string) (string, bool) {
	sep := byte(0)
	for i := 0; i < len(t); i++ {
		c := t[i]
		if c == '-' || c == '.' || c == '/' {
			sep = c
			break
		}
		if c < '0' || c > '9' {
			return "", false
		}
	}
	if sep == 0 {
		return "", false
	}
	end := 0
	for end < len(t) && (t[end] >= '0' && t[end] <= '9' || t[end] == sep) {
		end++
	}
	nums := strings.Split(t[:end], string(sep))
	if len(nums) != 3 {
		return "", false
	}
	var v [3]int
	for i, s := range nums {
		n, err := strconv.Atoi(s)
		if err != nil || s == "" {
			return "", false
		}
		v[i] = n
	}
	var year, month, day int
	iso := v[0] >= 1000
	switch {
	case iso: // Г-М-Д / Г.М.Д / Г/М/Д
		year, month, day = v[0], v[1], v[2]
	case sep == '.': // Д.М.Г
		day, month, year = v[0], v[1], v[2]
	default: // М/Д/Г и М-Д-Г
		month, day, year = v[0], v[1], v[2]
	}
	// «13/05/2026» — европейский порядок с косой чертой
	if !iso && month > 12 && day <= 12 {
		month, day = day, month
	}
	if year < 100 {
		year += 2000
	}
	if year < 1900 || year > 9999 {
		return "", false
	}

	// опциональное время: «Ч:ММ[:СС]» до конца строки
	hour, min, sec := 0, 0, 0
	rest := strings.TrimSpace(t[end:])
	if rest != "" {
		rest = strings.TrimPrefix(rest, "T")
		parts := strings.Split(rest, ":")
		if len(parts) < 2 || len(parts) > 3 {
			return "", false
		}
		var err error
		if hour, err = strconv.Atoi(parts[0]); err != nil {
			return "", false
		}
		if min, err = strconv.Atoi(parts[1]); err != nil {
			return "", false
		}
		if len(parts) == 3 {
			if sec, err = strconv.Atoi(parts[2]); err != nil {
				return "", false
			}
		}
	}

	// валидация: time.Date нормализует несуществующие даты — ловим это
	tm := time.Date(year, time.Month(month), day, hour, min, sec, 0, time.UTC)
	if tm.Year() != year || int(tm.Month()) != month || tm.Day() != day {
		return "", false
	}
	return formatParsedDate(tm), true
}

// display — представление значения для предпросмотра.
func display(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprint(t)
	}
}
