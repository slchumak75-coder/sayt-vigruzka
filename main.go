// Команда sayt-vigruzka — конвертер Excel-таблиц в формат выгрузки на сайт.
//
// Режимы работы:
//   - по умолчанию: локальный веб-интерфейс (браузер откроется сам);
//   - -convert file.xlsx: конвертация из командной строки без интерфейса.
//
// Сборка: см. .github/workflows/build.yml (GitHub Actions собирает .exe
// для Windows при каждом push и выпускает релиз по тегу v*).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/buildinfo"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/convert"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/mapping"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/server"
)

func main() {
	convertPath := flag.String("convert", "", "путь к исходному .xlsx: конвертация без интерфейса")
	outPath := flag.String("out", "", "путь выходного файла (по умолчанию <имя>_выгрузка.xlsx)")
	profile := flag.String("profile", "", "профиль: имя из profiles/ или путь к JSON-файлу настроек")
	headerRow := flag.Int("header-row", 0, "строка заголовков исходного файла (0 — как в профиле)")
	port := flag.Int("port", 8765, "порт веб-интерфейса (берётся следующий свободный)")
	noBrowser := flag.Bool("no-browser", false, "не открывать браузер автоматически")
	showVersion := flag.Bool("version", false, "показать версию и выйти")
	flag.Parse()

	if *showVersion {
		fmt.Printf("sayt-vigruzka %s", buildinfo.Version)
		if buildinfo.Commit != "" {
			fmt.Printf(" (%s)", buildinfo.Commit)
		}
		fmt.Println()
		return
	}

	if *convertPath != "" {
		if err := runConvert(*convertPath, *outPath, *profile, *headerRow); err != nil {
			fmt.Fprintln(os.Stderr, "Ошибка:", err)
			os.Exit(1)
		}
		return
	}

	err := server.Run(server.Config{
		Port:        *port,
		OpenBrowser: !*noBrowser,
		Version:     buildinfo.Version,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "Ошибка:", err)
		os.Exit(1)
	}
}

// runConvert — CLI-конвертация: один входной файл, один выходной.
func runConvert(inPath, outPath, profileSpec string, headerRow int) error {
	m, err := loadMapping(profileSpec)
	if err != nil {
		return err
	}
	if headerRow > 0 {
		m.Options.HeaderRow = headerRow
	}

	f, err := os.Open(inPath)
	if err != nil {
		return fmt.Errorf("не удалось открыть файл: %w", err)
	}
	defer f.Close()

	res, err := convert.Convert(f, m)
	if err != nil {
		return err
	}

	if outPath == "" {
		base := strings.TrimSuffix(filepath.Base(inPath), filepath.Ext(inPath))
		outPath = base + "_выгрузка.xlsx"
	}
	if err := os.WriteFile(outPath, res.Buffer.Bytes(), 0o644); err != nil {
		return fmt.Errorf("не удалось записать результат: %w", err)
	}

	for _, w := range res.Warnings {
		fmt.Println("Предупреждение:", w)
	}
	fmt.Printf("Готово: %s (строк данных: %d)\n", outPath, res.RowCount)
	return nil
}

// loadMapping загружает профиль: "" — профиль по умолчанию,
// путь к .json-файлу — напрямую, иначе — имя профиля из profiles/.
func loadMapping(spec string) (*mapping.Mapping, error) {
	if spec == "" {
		return mapping.Default(), nil
	}
	var data []byte
	var err error
	if strings.HasSuffix(strings.ToLower(spec), ".json") ||
		strings.ContainsAny(spec, `/\`) {
		data, err = os.ReadFile(spec)
		if err != nil {
			return nil, fmt.Errorf("не удалось прочитать профиль %q: %w", spec, err)
		}
	} else {
		path := filepath.Join("profiles", spec+".json")
		data, err = os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("профиль %q не найден (искали в %s): %w", spec, path, err)
		}
	}
	m := &mapping.Mapping{}
	if err := json.Unmarshal(data, m); err != nil {
		return nil, fmt.Errorf("некорректный JSON профиля: %w", err)
	}
	m.NormalizeFill()
	return m, nil
}
