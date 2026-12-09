// Package mapping описывает схему сопоставления столбцов исходного файла
// с целевыми столбцами формата выгрузки.
//
// Идея: у каждого целевого столбца есть постоянный ID (номер) и список
// правил-«путей»: «если в новом файле есть столбец с названием X — его
// значения кладём в столбец №N». Названия сравниваются после Normalize,
// поэтому регистр, лишние пробелы и пунктуация не мешают.
//
// Правила живут в JSON-профиле (profiles/*.json), который можно сохранить
// и загрузить для каждого типа исходных файлов.
package mapping

import (
	"fmt"
	"sort"
	"strings"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/columns"
)

// RuleTypeEq — точное совпадение названия (после Normalize).
const RuleTypeEq = "eq"

// RuleTypeContains — название источника содержит указанное (или наоборот).
const RuleTypeContains = "contains"

// Rule — одно правило «путь»: какое название в исходном файле соответствует
// целевому столбцу.
type Rule struct {
	// Type: "eq" или "contains".
	Type string `json:"type"`
	// Value — название столбца в загружаемом файле.
	Value string `json:"value"`
}

// ColumnMap — настройки одного целевого столбца в профиле.
type ColumnMap struct {
	// ID — номер целевого столбца (см. columns.All). Постоянный.
	ID int `json:"id"`
	// Rules — правила по названиям; проверяются сверху вниз.
	Rules []Rule `json:"rules"`
	// SourceIndex — закрепить за конкретным столбцом источника (1-based).
	// 0 = выбирать автоматически по Rules. Имеет приоритет над Rules.
	SourceIndex int `json:"sourceIndex"`
	// Default — подставить, если в источнике значение пустое/не найдено.
	Default string `json:"default"`
	// AsText — принудительно записывать как текст.
	// nil = значение по умолчанию из columns.Column.AsText.
	AsText *bool `json:"asText,omitempty"`
}

// Options — общие настройки конвертации (внутри профиля).
type Options struct {
	// HeaderRow — строка заголовков исходного файла (1-based).
	HeaderRow int `json:"headerRow"`
	// Explanations — дописывать блок пояснений вниз выходного файла.
	Explanations bool `json:"explanations"`
	// FractionAsText — дробные числа записывать текстом с запятой («213,30»).
	FractionAsText bool `json:"fractionAsText"`
	// Decimals — «auto» или 0..4: сколько знаков после запятой
	// при FractionAsText (вместо «213,3» получится «213,30»).
	Decimals string `json:"decimals"`
	// StopAtEmptyRow — остановиться на первой полностью пустой строке
	// (в шаблоне данные отделены от блока пояснений пустыми строками).
	StopAtEmptyRow bool `json:"stopAtEmptyRow"`
	// Sheet — лист-источник; "" = первый лист файла.
	Sheet string `json:"sheet"`
	// TargetSheet — имя листа в выходном файле (в шаблоне — «data»).
	TargetSheet string `json:"targetSheet"`
}

// Mapping — профиль сопоставления: порядок столбцов + правила + опции.
type Mapping struct {
	Version int    `json:"version"`
	Name    string `json:"name,omitempty"`
	Options Options `json:"options"`
	// Columns — столбцы в ПОРЯДКЕ ВЫХОДНОГО файла. Перестановка элементов
	// меняет порядок в выгрузке; ID внутри не меняются.
	Columns []*ColumnMap `json:"columns"`
}

// Resolution — результат сопоставления одного целевого столбца.
type Resolution struct {
	ID int `json:"id"`
	// SourceIndex — 1-based номер столбца в источнике; 0 — не найдено.
	SourceIndex int `json:"sourceIndex"`
	// MatchedBy — описание того, что сработало (для интерфейса).
	MatchedBy string `json:"matchedBy"`
}

// DefaultOptions — настройки по умолчанию (повторяют шаблон).
func DefaultOptions() Options {
	return Options{
		HeaderRow:      1,
		Explanations:   true,
		FractionAsText: true,
		Decimals:       "auto",
		StopAtEmptyRow: true,
		TargetSheet:    "data",
	}
}

// Default возвращает профиль по умолчанию: все столбцы формата с полным
// набором правил (ключ + все алиасы columns.All).
func Default() *Mapping {
	m := &Mapping{Version: 1, Options: DefaultOptions()}
	m.NormalizeFill()
	return m
}

// Normalize приводит название столбца к сравнимому виду:
// нижний регистр, ё→е, дефисы удаляются, прочая пунктуация → пробел,
// лишние пробелы схлопываются.
//
// «Штрих-код», «ШТРИХ КОД» и « штрихкод  » → «штрихкод».
func Normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "ё", "е")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '-':
			// удаляем без пробела: «штрих-код» == «штрихкод»
		case '_', '"', '\'', '`', '«', '»', ',', ';', ':', '.', '/', '\\',
			'(', ')', '[', ']', '{', '}', '=', '+', '*', '№':
			// «vendor_code» == «vendor code»
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// NormalizeFill приводит профиль к целостному состоянию (идемпотентно):
//   - заполняет нулевые опции значениями по умолчанию;
//   - удаляет столбцы с неизвестными ID и дубликаты;
//   - добавляет недостающие столбцы формата (в конец, в порядке columns.All).
func (m *Mapping) NormalizeFill() {
	if m.Version == 0 {
		m.Version = 1
	}
	if m.Options.HeaderRow <= 0 {
		m.Options.HeaderRow = 1
	}
	if m.Options.TargetSheet == "" {
		m.Options.TargetSheet = "data"
	}
	if m.Options.Decimals == "" {
		m.Options.Decimals = "auto"
	}

	seen := make(map[int]bool, len(columns.All))
	cols := make([]*ColumnMap, 0, len(columns.All))
	for _, cm := range m.Columns {
		if cm == nil || columns.ByID(cm.ID) == nil || seen[cm.ID] {
			continue
		}
		seen[cm.ID] = true
		if cm.Rules == nil {
			cm.Rules = []Rule{}
		}
		cols = append(cols, cm)
	}
	for _, c := range columns.All {
		if seen[c.ID] {
			continue
		}
		cm := &ColumnMap{ID: c.ID, Rules: []Rule{}}
		cm.Rules = append(cm.Rules, Rule{Type: RuleTypeEq, Value: c.Key})
		for _, a := range c.Aliases {
			cm.Rules = append(cm.Rules, Rule{Type: RuleTypeEq, Value: a})
		}
		cols = append(cols, cm)
	}
	m.Columns = cols
}

// Resolve сопоставляет столбцы источника с целевыми столбцами.
// Алгоритм (детерминированный):
//  1. столбцы, закреплённые вручную (SourceIndex > 0), занимают свой источник;
//  2. точные совпадения правил (type=eq) — столбцы обходятся в порядке
//     выходного файла, первый нашедший забирает источник;
//  3. частичные совпадения (contains, а также eq-правила как подстрока) —
//     собираются все пары (столбец, источник) и жадно раздаются по убыванию
//     длины совпавшего названия: чем точнее совпадение, тем приоритетнее.
//
// Каждый столбец источника достаётся не более чем одному целевому столбцу.
func Resolve(headers []string, m *Mapping) []Resolution {
	norm := make([]string, len(headers))
	for i, h := range headers {
		norm[i] = Normalize(h)
	}

	res := make([]Resolution, len(m.Columns))
	claimed := make(map[int]bool) // номер источника (1-based) → занят

	// 1. ручные закрепления
	for i, cm := range m.Columns {
		res[i].ID = cm.ID
		if cm.SourceIndex > 0 {
			res[i].SourceIndex = cm.SourceIndex
			res[i].MatchedBy = "закреплён вручную"
			claimed[cm.SourceIndex] = true
		}
	}

	// 2. точные совпадения
	for i, cm := range m.Columns {
		if res[i].SourceIndex != 0 {
			continue
		}
	headerLoop:
		for hi := range headers {
			if claimed[hi+1] || norm[hi] == "" {
				continue
			}
			for _, rule := range cm.Rules {
				rv := Normalize(rule.Value)
				if rv != "" && rv == norm[hi] {
					res[i].SourceIndex = hi + 1
					res[i].MatchedBy = "равно: " + rule.Value
					claimed[hi+1] = true
					break headerLoop
				}
			}
		}
	}

	// 3. частичные совпадения — глобальный жадный выбор
	type pair struct {
		col, head, score int
		rule             string
	}
	var pairs []pair
	for i, cm := range m.Columns {
		if res[i].SourceIndex != 0 {
			continue
		}
		for hi := range headers {
			if claimed[hi+1] || norm[hi] == "" {
				continue
			}
			best, bestLen := "", 0
			for _, rule := range cm.Rules {
				rv := Normalize(rule.Value)
				if rv == "" {
					continue
				}
				if containsMatch(norm[hi], rv) && len(rv) > bestLen {
					best, bestLen = rule.Value, len(rv)
				}
			}
			if best != "" {
				pairs = append(pairs, pair{col: i, head: hi, score: bestLen, rule: best})
			}
		}
	}
	sort.SliceStable(pairs, func(a, b int) bool {
		if pairs[a].score != pairs[b].score {
			return pairs[a].score > pairs[b].score
		}
		if pairs[a].col != pairs[b].col {
			return pairs[a].col < pairs[b].col
		}
		return pairs[a].head < pairs[b].head
	})
	for _, p := range pairs {
		if res[p.col].SourceIndex != 0 || claimed[p.head+1] {
			continue
		}
		res[p.col].SourceIndex = p.head + 1
		res[p.col].MatchedBy = "содержит: " + p.rule
		claimed[p.head+1] = true
	}

	return res
}

// containsMatch: «источник содержит алиас» или «алиас содержит источник».
// Обе части должны быть не короче 4 символов, чтобы не ловить мусор.
func containsMatch(header, alias string) bool {
	if len(header) < 4 || len(alias) < 4 {
		return false
	}
	return strings.Contains(header, alias) || strings.Contains(alias, header)
}

// Warnings возвращает предупреждения по результатам сопоставления:
// несопоставленные столбцы, битые ручные закрепления и т.п.
// width — число столбцов в исходном файле.
func Warnings(m *Mapping, res []Resolution, width int) []string {
	var out []string
	pinned := make(map[int]string)
	for i, cm := range m.Columns {
		def := columns.ByID(cm.ID)
		name := fmt.Sprintf("#%d", cm.ID)
		if def != nil {
			name = fmt.Sprintf("#%d %s (%s)", def.ID, def.Key, def.Description)
		} else {
			out = append(out, fmt.Sprintf("неизвестный столбец ID=%d в настройках — пропущен", cm.ID))
		}
		if cm.SourceIndex > 0 {
			if prev, ok := pinned[cm.SourceIndex]; ok {
				out = append(out, fmt.Sprintf(
					"%s: закреплён за столбцом источника №%d, но он уже занят (%s)",
					name, cm.SourceIndex, prev))
			} else {
				pinned[cm.SourceIndex] = name
			}
			if cm.SourceIndex > width {
				out = append(out, fmt.Sprintf(
					"%s: в исходном файле только %d столбцов — закреплённый №%d отсутствует",
					name, width, cm.SourceIndex))
			}
			continue
		}
		if i < len(res) && res[i].SourceIndex == 0 && cm.Default == "" {
			out = append(out, fmt.Sprintf("%s: источник не найден — столбец будет пустым", name))
		}
	}
	return out
}
