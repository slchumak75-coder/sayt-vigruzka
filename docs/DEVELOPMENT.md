# Разработка: инструкция для человека или агента

Этот документ — точка входа, если нужно продолжить работу над проектом.
Прочитайте сначала его, затем `README.md` (что это за программа) и
`docs/ARCHITECTURE.md` (как устроено).

## 1. Текущее состояние

* Ветка: `arena/530b2707-sayt-vigruzka` (ветка сессии; работает от
  `main` от коммита `33a0153`).
* Реализовано: весь MVP (см. `docs/CHANGELOG.md`, версия 0.1.0) —
  веб-интерфейс, профили, конвертация, CLI, тесты, CI, документация.
* Сборка: GitHub Actions (`.github/workflows/build.yml`) — тесты на
  Linux + `sayt-vigruzka.exe` (windows/amd64) как артефакт; релиз по
  тегу `v*`.

## 2. Требования

* Go **1.26+** (так требует `excelize v2.11.1`; в CI используется
  `go-version: stable`).
* Доступ к `proxy.golang.org` при первом `go mod tidy` (или `GOPROXY=direct`
  с доступом к `github.com`).
* Для интерфейса ничего дополнительного не нужно: HTML/CSS/JS лежат в
  `internal/server/web/` и встраиваются в бинарник через `go:embed`.

## 3. Команды

```bash
go mod tidy            # сформировать go.sum (обязательно перед первой сборкой)
go vet ./...
go test ./...          # все тесты, включая сквозной на шаблоне
go run .               # запуск веб-интерфейса (http://127.0.0.1:8765/)
go run . -no-browser -port 9000
go run . -convert "ТД Комплект выгрузка сайт.xlsx" -out /tmp/out.xlsx
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o dist/sayt-vigruzka.exe .
gofmt -l .             # проверка форматирования (не запускалась в CI — при желании добавить)
```

Единственный внешний модуль — `github.com/xuri/excelize/v2` (чтение/запись
xlsx). API, на который опирается код (проверяйте по исходникам версии из
`go.mod`): `OpenReader`, `GetRows`, `GetCellType`, `GetCellValue`,
`SetCellValue`, `NewSheet`, `DeleteSheet`, `SetActiveSheet`,
`GetSheetIndex`, `WriteToBuffer`, `ExcelDateToTime`, `CoordinatesToCellName`.

## 4. CI/CD (GitHub Actions)

Workflow: `.github/workflows/build.yml`

| Job | Когда | Что делает |
|---|---|---|
| `test` | каждый push/PR | `go mod tidy` → `go vet ./...` → `go test ./...` |
| `build-windows` | после `test` | кросс-компиляция windows/amd64, артефакт `sayt-vigruzka-windows-amd64` |
| `release` | только тег `v*` | `gh release create` с `.exe` |

Важно:

* **`go.sum` намеренно не хранится** — каждый прогон делает
  `go mod tidy` (нужен `permissions: contents: write` уже задан).
  Если захочется закоммитить `go.sum` — выполните `go mod tidy`
  локально и закоммитьте оба файла, workflow это переживёт.
* ldflags подставляют версию из тега в
  `internal/buildinfo.Version` (`-X github.com/slchumak75-coder/sayt-vigruzka/internal/buildinfo.Version=...`).
* Выпуск релиза: `git tag v0.2.0 && git push origin v0.2.0` — Actions
  соберёт и приложит `.exe` к Release.

## 4.1. Как читать ошибки CI (важно для агента!)

Логи GitHub Actions скачиваются с хоста `results-receiver.actions.githubusercontent.com`,
который может быть недоступен из песочницы агента. Рабочие каналы —
**GitHub API на `api.github.com`**:

```bash
# состояние последних прогонов
gh run list --limit 5

# какие упавшие шаги
gh api repos/<owner>/<repo>/actions/runs/<RUN_ID>/jobs \
  --jq '.jobs[] | {name, conclusion, steps: [.steps[] | select(.conclusion=="failure") | .name]}'

# ПОЛНЫЙ текст ошибок go vet / go test — шаг «Диагностика CI»
# публикует его в отдельный check-run:
SHA=$(git rev-parse HEAD)
CRID=$(gh api "repos/<owner>/<repo>/commits/$SHA/check-runs" \
  --jq '.check_runs[] | select(.name=="Диагностика CI") | .id')
gh api "repos/<owner>/<repo>/check-runs/$CRID" --jq '.output.text'

# первые строки ошибок — аннотации workflow (шаги go vet / go test)
gh api "repos/<owner>/<repo>/check-runs/<TEST_JOB_ID>/annotations" --jq '.[] | .message'
```

Схема работает так: при падении `go vet`/`go test` workflow печатает первые
10 строк как `::error::`-аннотации, а полный лог кладёт в `output.text`
check-run'а «Диагностика CI» (для этого workflowу выдан `checks: write`).

## 4.2. Смоук-тест интерфейса

```bash
npm install --prefix tools/ui-smoke --no-audit --no-fund
node tools/ui-smoke/test.js        # или: npm test --prefix tools/ui-smoke
```

Прогоняет `internal/server/web/app.js` в jsdom с мок-API: инициализация,
рендер26 столбцов, загрузка файла, добавление правила, предпросмотр,
конвертация. Запускается в CI (job `ui-smoke`) — **падает при любой
ошибке JS в интерфейсе** (например, опечатке в id элемента).

## 5. Как устроена логика (краткая карта кода)

```
загрузка файла ─► server.readUpload (file + mapping JSON из формы)
              ─► convert.Parse / Prepare / Convert
                    ├─ readSheet: лист, headerRow, типы ячеек, стоп на пустой строке
                    ├─ mapping.Resolve: правила → номера столбцов источника
                    ├─ cellValue/convertNumber/normalizeDate: значение → тип выгрузки
                    └─ WriteXLSX: шапка-ключи, данные, пояснения (столбцы 18/20)
```

Правила игры при изменениях:

* **Ничего не хардкодить в UI** — интерфейс получает столбцы формата
  из `GET /api/defaults` (источник — `columns.All`).
* **ID столбцов не переименовывать и не перенумеровывать** — на них
  ссылаются сохранённые профили пользователей.
* **Профиль после `json.Unmarshal` всегда прогнать через
  `NormalizeFill()`** — иначе старые/неполные профили ломают вывод.
* Новые опции конвертации добавлять в `mapping.Options` + интерфейс
  (блок «Настройки») + документацию в `ARCHITECTURE.md`.

## 6. Тесты

* `internal/mapping` — нормализация, `Resolve` на шаблонных / русских /
  английских заголовках, приоритет `contains`, закрепления, warnings.
* `internal/convert` — сквозной тест на реальном файле
  `ТД Комплект выгрузка сайт.xlsx` (106 строк данных, пояснения со
  строки 111, `price` = «213,30», штрихкод текстом) и синтетический
  файл (числа, текст, пустая строка-разделитель, default-значения).

Правило: **любое изменение логики конвертации сопровождается тестом**
в `internal/convert/convert_test.go`. Тесты гоняются в CI на каждый push —
сломанная сборка не пройдёт.

## 7. Пошаговый сценарий «сделать изменение»

1. Убедиться, что CI зелёный на текущем коммите.
2. Изменить код (см. таблицу точек расширения в `ARCHITECTURE.md`).
3. `go vet ./... && go test ./...` (локально; если Go нет — полагаться
   на CI, запушив ветку и проверив `gh run list` / `gh run view --log`).
4. Дописать тест.
5. Дописать `docs/CHANGELOG.md` (секция Unreleased).
6. Запушить ветку; проверить workflow.
7. При готовности выпустить версию: обновить CHANGELOG (версия+дата),
   `git tag vX.Y.Z && git push origin vX.Y.Z`.

## 8. Известные ограничения / идеи на будущее

* Один файл за раз (так решил пользователь); при необходимости —
  объединение нескольких файлов.
* Нет валидации «данные против формата сайта» (обязательные поля,
  диапазоны цен) — можно добавить проверку в `Prepare`.
* Правила только `eq`/`contains` (без регулярных выражений) —
  осознанное упрощение интерфейса.
* Импорт/экпорт профиля в файл из интерфейса (сейчас — только
  `profiles/` на диске; профиль можно скопировать руками).
* `gofmt`/`golangci-lint` в CI не включены (в песочнице агента нет
  Go-тулчейна) — при желании добавить шаг в workflow.

## 9. Чек-лист для агента (начать с этого)

```bash
git status && git log --oneline -3      # где мы
cat docs/CHANGELOG.md                   # что уже сделано
ls internal/*/ && cat go.mod            # структура и версии
gh run list --limit 5                   # состояние CI
```

Если CI зелёный, рабочее дерево чистое и задача ясна — действуйте по
пунктам раздела 7. Все вопросы по смыслу формата — в `README.md`
(раздел «Как пользоваться») и в пояснениях самого шаблона
`ТД Комплект выгрузка сайт.xlsx` (строки 111–136).
