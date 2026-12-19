// Package columns описывает целевые столбцы формата выгрузки на сайт.
//
// Источник истины — файл «ТД Комплект выгрузка сайт.xlsx»:
//   - строка 1 листа «data» — ключи столбцов (26 шт.);
//   - строки 111–136 — пояснения: в столбце 18 ключ, в столбце 20 описание.
//
// Каждый столбец имеет стабильный ID (номер). При перестановке столбцов
// в интерфейсе ID не меняются, поэтому сохранённые профили сопоставления
// продолжают работать.
package columns

// Column — описание одного целевого столбца.
type Column struct {
	// ID — постоянный номер столбца (1..26). Не меняется никогда.
	ID int
	// Key — ключ в шапке выходного файла (row 1).
	Key string
	// Description — человекочитаемое описание из шаблона (пояснения внизу).
	Description string
	// Aliases — варианты названия этого столбца в загружаемых файлах.
	// Используются автосопоставлением; сравниваются после Normalize
	// (см. пакет mapping): регистр не важен, ё=е, пунктуация отбрасывается.
	Aliases []string
	// AsText = true — значения по умолчанию всегда записываются текстом
	// (даже если в источнике это число). Нужно, например, для штрихкода.
	AsText bool
}

// All — все26 столбцов формата в порядке по умолчанию.
// Порядок здесь = порядок в выходном файле по умолчанию.
var All = []Column{
	{
		ID: 1, Key: "parentid_name1", Description: "Название категории",
		Aliases: []string{
			"категория", "категория товара", "категория товаров",
			"родительская категория", "раздел", "раздел каталога",
			"группа", "category", "cat", "group",
		},
	},
	{
		ID: 2, Key: "name", Description: "Наименование",
		Aliases: []string{
			"name", "наименование", "наименование товара", "наименование позиции",
			"название", "название товара", "номенклатура", "товар",
			"product", "title", "item name",
		},
	},
	{
		ID: 3, Key: "vendor_code", Description: "Артикул",
		Aliases: []string{
			"vendor_code", "артикул", "артикул товара", "артикл",
			"sku", "код", "код товара", "vendor code", "part number",
		},
	},
	{
		ID: 4, Key: "brand", Description: "Бренд",
		Aliases: []string{
			"brand", "бренд", "марка", "торговая марка",
		},
	},
	{
		ID: 5, Key: "price", Description: "Розничная цена",
		Aliases: []string{
			"price", "цена", "розничная цена", "цена розничная",
			"цена продажи", "retail price",
		},
	},
	{
		ID: 6, Key: "price_recommended", Description: "Рекомендованая цена",
		Aliases: []string{
			"price_recommended", "рекомендованная цена", "рекомендованная",
			"рекомендованная розничная цена", "recommended price",
		},
	},
	{
		ID: 7, Key: "price_wholesale", Description: "Оптовая цена",
		Aliases: []string{
			"price_wholesale", "оптовая цена", "цена опт", "опт цена",
			"wholesale price",
		},
	},
	{
		ID: 8, Key: "warehouse_all", Description: "Остаток товара в днях",
		Aliases: []string{
			"warehouse_all", "остаток", "остаток на складе", "остаток товара",
			"остаток в днях", "наличие", "склад", "stock",
		},
	},
	{
		ID: 9, Key: "delivery", Description: "Дата ближайшей поставки",
		Aliases: []string{
			"delivery", "поставка", "дата поставки", "дата ближайшей поставки",
			"поступление", "дата поступления", "срок поставки",
			"предполагаемая поставка",
		},
	},
	{
		ID: 10, Key: "barcode", Description: "Штрихкод", AsText: true,
		Aliases: []string{
			"barcode", "штрихкод", "штрих-код", "штрих код", "штриховой код",
			"ean", "ean13", "gtin", "upc",
		},
	},
	{
		ID: 11, Key: "country", Description: "Страна изготовитель",
		Aliases: []string{
			"country", "страна", "страна изготовитель", "страна производства",
			"страна происхождения",
		},
	},
	{
		ID: 12, Key: "description_short", Description: "Краткая характеристика",
		Aliases: []string{
			"description_short", "краткое описание", "краткая характеристика",
			"описание краткое", "short description",
		},
	},
	{
		ID: 13, Key: "description", Description: "Полная характеристика",
		Aliases: []string{
			"description", "описание", "описание товара", "полное описание",
			"полная характеристика", "характеристики", "detailed description",
		},
	},
	{
		ID: 14, Key: "prop_warranty", Description: "Срок гарантии в месяцах",
		Aliases: []string{
			"prop_warranty", "гарантия", "срок гарантии", "гарантийный срок",
			"warranty",
		},
	},
	{
		ID: 15, Key: "prop_quantity_min", Description: "Минимальное количество для продажи",
		Aliases: []string{
			"prop_quantity_min", "минимальное количество", "мин. количество",
			"минимальное кол-во", "минимальный заказ", "min quantity",
		},
	},
	{
		ID: 16, Key: "prop_length", Description: "Длина товара в метрах",
		Aliases: []string{
			"prop_length", "длина", "длина товара", "length",
		},
	},
	{
		ID: 17, Key: "prop_width", Description: "Ширина товара в метрах",
		Aliases: []string{
			"prop_width", "ширина", "ширина товара", "width",
		},
	},
	{
		ID: 18, Key: "prop_height", Description: "Высота товара в метрах",
		Aliases: []string{
			"prop_height", "высота", "высота товара", "height",
		},
	},
	{
		ID: 19, Key: "prop_weight_gross", Description: "Вес брутто в кг",
		Aliases: []string{
			"prop_weight_gross", "вес", "вес брутто", "масса", "масса брутто",
			"weight", "gross weight",
		},
	},
	{
		ID: 20, Key: "prop_unit", Description: "Единица измерения",
		Aliases: []string{
			"prop_unit", "единица измерения", "ед. измерения", "ед измерения",
			"единица", "уе", "unit", "uom",
		},
	},
	{
		ID: 21, Key: "prop_manufacturer", Description: "Производитель",
		Aliases: []string{
			"prop_manufacturer", "производитель", "изготовитель",
			"завод изготовитель", "manufacturer",
		},
	},
	{
		ID: 22, Key: "prop_importer", Description: "Импортер",
		Aliases: []string{
			"prop_importer", "импортер", "importer",
		},
	},
	{
		ID: 23, Key: "prop_promo_price", Description: "Акционная цена",
		Aliases: []string{
			"prop_promo_price", "акционная цена", "цена акции", "акция цена",
			"промо цена", "promo price",
		},
	},
	{
		ID: 24, Key: "prop_promo_date_finish", Description: "Дата окончания акции",
		Aliases: []string{
			"prop_promo_date_finish", "дата окончания акции", "окончание акции",
			"конец акции", "дата конца акции", "promo end date",
		},
	},
	{
		ID: 25, Key: "media_img", Description: "Ссылка на картинку",
		Aliases: []string{
			"media_img", "картинка", "картинки", "фото", "фотография",
			"изображение", "ссылка на картинку", "ссылка на фото",
			"image", "img",
		},
	},
	{
		ID: 26, Key: "media_video", Description: "Ссылка на видео",
		Aliases: []string{
			"media_video", "видео", "ссылка на видео", "video",
		},
	},
}

// ByID возвращает столбец по номеру или nil, если номера нет.
func ByID(id int) *Column {
	for i := range All {
		if All[i].ID == id {
			return &All[i]
		}
	}
	return nil
}
