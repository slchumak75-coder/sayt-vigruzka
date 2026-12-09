package mapping

import (
	"strings"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/columns"
)

func TestNormalize(t *testing.T) {
	cases := map[string]string{
		"Штрих-Код ":      "штрихкод",
		"ШТРИХ КОД":       "штрих код",
		"ЕД. измерения":   "ед измерения",
		"ёлка":            "елка",
		"  Цена, руб.  ":  "цена руб",
		"vendor_code":     "vendor code",
		"Наименование":    "наименование",
	}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, ожидалось %q", in, got, want)
		}
	}
}

func TestDefaultCoversAllColumns(t *testing.T) {
	m := Default()
	if len(m.Columns) != len(columns.All) {
		t.Fatalf("в профиле %d столбцов, ожидалось %d", len(m.Columns), len(columns.All))
	}
	seen := map[int]bool{}
	for i, cm := range m.Columns {
		if cm.ID != columns.All[i].ID {
			t.Errorf("столбец %d: ID=%d, ожидалось %d", i, cm.ID, columns.All[i].ID)
		}
		if seen[cm.ID] {
			t.Errorf("дубликат ID=%d", cm.ID)
		}
		seen[cm.ID] = true
		if len(cm.Rules) < 2 {
			t.Errorf("ID=%d: слишком мало правил (%d)", cm.ID, len(cm.Rules))
		}
	}
	if m.Options.HeaderRow != 1 || m.Options.TargetSheet != "data" {
		t.Errorf("некорректные опции по умолчанию: %+v", m.Options)
	}
}

// templateHeaders — шапка «ТД Комплект выгрузка сайт.xlsx».
func templateHeaders() []string {
	return []string{
		"parentid_name1", "name", "vendor_code", "brand", "price",
		"price_recommended", "price_wholesale", "warehouse_all", "delivery",
		"barcode", "country", "description_short", "description",
		"prop_warranty", "prop_quantity_min", "prop_length", "prop_width",
		"prop_height", "prop_weight_gross", "prop_unit", "prop_manufacturer",
		"prop_importer", "prop_promo_price", "prop_promo_date_finish",
		"media_img", "media_video",
	}
}

func TestResolveTemplateHeaders(t *testing.T) {
	headers := templateHeaders()
	m := Default()
	res := Resolve(headers, m)
	for i, r := range res {
		if r.SourceIndex != i+1 {
			t.Errorf("столбец #%d %s: источник %d, ожидалось %d (%s)",
				r.ID, columns.ByID(r.ID).Key, r.SourceIndex, i+1, r.MatchedBy)
		}
	}
	if w := Warnings(m, res, len(headers)); len(w) != 0 {
		t.Errorf("неожиданные предупреждения: %v", w)
	}
}

func TestResolveRussianHeaders(t *testing.T) {
	headers := []string{
		"Категория", "Наименование", "Артикул", "Бренд", "Цена",
		"Рекомендованная цена", "Оптовая цена", "Остаток на складе",
		"Дата поставки", "Штрихкод", "Страна", "Краткое описание",
		"Описание", "Гарантия", "Минимальное количество", "Длина",
		"Ширина", "Высота", "Вес брутто", "Единица измерения",
		"Производитель", "Импортер", "Акционная цена",
		"Дата окончания акции", "Фото", "Видео",
	}
	m := Default()
	res := Resolve(headers, m)
	for i, r := range res {
		if r.SourceIndex != i+1 {
			t.Errorf("столбец #%d %s: источник %d, ожидалось %d (%s)",
				r.ID, columns.ByID(r.ID).Key, r.SourceIndex, i+1, r.MatchedBy)
		}
	}
}

func TestResolveEnglishHeaders(t *testing.T) {
	headers := []string{"Category", "Name", "SKU", "Brand", "Price", "Barcode"}
	m := Default()
	res := Resolve(headers, m)
	want := map[int]int{1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 10: 6}
	for _, r := range res {
		if exp, ok := want[r.ID]; ok && r.SourceIndex != exp {
			t.Errorf("столбец #%d: источник %d, ожидалось %d (%s)",
				r.ID, r.SourceIndex, exp, r.MatchedBy)
		}
	}
	if res[0].SourceIndex != 1 {
		t.Errorf("#1 parentid_name1: %d, ожидалось 1", res[0].SourceIndex)
	}
}

// Проверка, что частичное совпадение «ценить» не крадёт столбцы с более
// точными названиями: «Рекомендованная цена» должна уйти в id6, а не в id5.
func TestResolveContainsPriority(t *testing.T) {
	headers := []string{"Цена розничная, руб.", "Цена рекомендованная", "Цена оптовая"}
	m := Default()
	res := Resolve(headers, m)
	byID := map[int]int{}
	for _, r := range res {
		byID[r.ID] = r.SourceIndex
	}
	if byID[5] != 1 {
		t.Errorf("#5 price: источник %d, ожидалось 1", byID[5])
	}
	if byID[6] != 2 {
		t.Errorf("#6 price_recommended: источник %d, ожидалось 2", byID[6])
	}
	if byID[7] != 3 {
		t.Errorf("#7 price_wholesale: источник %d, ожидалось 3", byID[7])
	}
}

func TestResolvePinnedSource(t *testing.T) {
	headers := []string{"Name", "Whatever"}
	m := Default()
	for _, cm := range m.Columns {
		if cm.ID == 3 { // vendor_code закрепляем за 2-м столбцом
			cm.SourceIndex = 2
		}
	}
	res := Resolve(headers, m)
	var vendor *Resolution
	for i := range res {
		if res[i].ID == 3 {
			vendor = &res[i]
		}
	}
	if vendor == nil || vendor.SourceIndex != 2 || !strings.Contains(vendor.MatchedBy, "вручную") {
		t.Errorf("закреплённый столбец: %+v", vendor)
	}
}

func TestWarningsUnmapped(t *testing.T) {
	headers := []string{"Name", "SKU", "Price", "Brand", "Category"}
	m := Default()
	res := Resolve(headers, m)
	w := Warnings(m, res, len(headers))
	// сопоставились1,2,3,4,5 → остальные21 столбец без источника
	if len(w) != len(columns.All)-5 {
		t.Errorf("предупреждений %d, ожидалось %d:\n%s",
			len(w), len(columns.All)-5, strings.Join(w, "\n"))
	}
	if !strings.Contains(strings.Join(w, "\n"), "prop_warranty") {
		t.Errorf("ожидалось предупреждение про prop_warranty:\n%s", strings.Join(w, "\n"))
	}
}

func TestNormalizeFillIdempotent(t *testing.T) {
	m := &Mapping{}
	m.NormalizeFill()
	n := len(m.Columns)
	m.NormalizeFill()
	if len(m.Columns) != n || n != len(columns.All) {
		t.Fatalf("NormalizeFill не идемпотентен: %d → %d (ожидалось %d)",
			n, len(m.Columns), len(columns.All))
	}
	// неизвестный ID отбрасывается, недостающий добавляется
	m.Columns = append(m.Columns, &ColumnMap{ID: 999})
	m.NormalizeFill()
	for _, cm := range m.Columns {
		if cm.ID == 999 {
			t.Error("неизвестный ID=999 должен быть удалён")
		}
	}
	if len(m.Columns) != len(columns.All) {
		t.Fatalf("после чистки %d столбцов, ожидалось %d", len(m.Columns), len(columns.All))
	}
}
