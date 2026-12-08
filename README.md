# Go DataMapper

Универсальная реализация паттерна Data Mapper на Go. Пакет не знает ничего о предметной области проекта: сущности и предметные запросы определяет сам проект-потребитель. В пакете — только механизм отображения структур на хранилище.

## Особенности

- **Разделение ответственности**: Сущности (entities) содержат только данные, мапперы (mappers) — только логику доступа к хранилищу
- **Универсальность**: Никаких доменных типов — `BaseMapper[T]` работает с любой структурой проекта
- **Диалекты СУБД**: PostgreSQL, MySQL, SQLite из коробки; другие SQL-СУБД — реализацией интерфейса `Dialect` (десяток строк)
- **QueryBuilder на squirrel**: Составные SELECT-запросы цепочкой `Where/OrderBy/Limit`; плейсхолдеры `?` диалект раскладывает сам (`$1, $2` для Postgres)
- **Маппинг по именам колонок**: колонки результата сопоставляются полям по db-тегам — порядок колонок в таблице не важен, лишние колонки отбрасываются
- **Авто-timestamps**: `Insert` проставляет `created_at` (если нулевая) и `updated_at`, `Update` — `updated_at`; поля в сущности необязательны
- **Транзакции поверх таблиц**: `store.WithinTx` — все мапперы Store в одной транзакции; ошибка или паника внутри — откат всего (с очисткой IdentityMap), успех — коммит
- **Identity Map**: Кэширование загруженных сущностей для предотвращения дублирования
- **Расширяемость**: Предметные запросы проект добавляет поверх `BaseMapper[T]` в своих мапперах

## Установка

```bash
go get github.com/Masterminds/squirrel # SQL-билдер, через который пакет генерирует запросы
go get github.com/lib/pq              # для PostgreSQL
go get github.com/go-sql-driver/mysql # для MySQL
go get modernc.org/sqlite             # для SQLite
```

## Быстрый старт

### 1. Инициализация Store

```go
import (
    "database/sql"
    "log"

    "github.com/lib/pq" // или драйвер вашей СУБД

    "yourproject/datamapper"
)

func main() {
    db, err := sql.Open("postgres", "user=postgres dbname=test sslmode=disable")
    if err != nil {
        log.Fatal(err)
    }
    defer db.Close()

    // Store: соединение + диалект + общий IdentityMap.
    // Для MySQL и SQLite - datamapper.MySQL / datamapper.SQLite
    store := datamapper.NewStore(db, datamapper.Postgres)
}
```

### 2. Определите свою сущность

```go
// Сущность - чистая структура данных без логики БД.
// Entity необязательна: достаточно экспортируемого поля ID uint.
type User struct {
    datamapper.Entity
    Name     string `db:"name"`
    Email    string `db:"email"`
    Age      int    `db:"age"`
    IsActive bool   `db:"is_active"`
}
```

### 3. Создайте свой маппер

```go
type UserMapper struct {
    *datamapper.BaseMapper[User]
}

func NewUserMapper(store *datamapper.Store) *UserMapper {
    return &UserMapper{
        BaseMapper: datamapper.NewBaseMapper[User](store, "users"),
    }
}

userMapper := NewUserMapper(store)
orderMapper := NewOrderMapper(store) // тот же Store - общая транзакция и кэш
```

### 4. CRUD операции

Все операции принимают `ctx` — по нему же внутри `WithinTx` мапперы находят транзакцию.

#### Создание записи

```go
ctx := context.Background()

user := &User{
    Name:     "John Doe",
    Email:    "john@example.com",
    Age:      30,
    IsActive: true,
}
err := userMapper.Insert(ctx, user)
fmt.Printf("User created with ID: %d\n", user.ID)
```

#### Поиск по ID

```go
user, err := userMapper.FindByID(ctx, 1)
if err != nil {
    log.Fatal(err)
}
fmt.Printf("Found user: %s\n", user.Name)

// Второй вызов с тем же ID берётся из IdentityMap - это тот же указатель
user2, _ := userMapper.FindByID(ctx, 1)
fmt.Printf("Same object: %v\n", user == user2)
```

#### Обновление записи

```go
user.Name = "John Smith"
err := userMapper.Update(ctx, user)
```

#### Удаление записи

```go
err := userMapper.Delete(ctx, 1)
```

#### Поиск всех записей

```go
users, err := userMapper.FindAll(ctx)
fmt.Printf("Found %d users\n", len(users))
```

#### Поиск с условием

```go
// Условие пишется с ? - диалект Store сам разложит их в $1, $2... (Postgres)
// или оставит ? (MySQL, SQLite)
users, err := userMapper.FindWhere(ctx, "age > ? AND is_active = ?", 25, true)
```

## Составные запросы (QueryBuilder)

`QueryBuilder` — коннектор между пакетом и SQL-билдером [squirrel](https://github.com/Masterminds/squirrel): условия, сортировки и пейджинг копятся в билдере, итоговый SQL собирает squirrel с плейсхолдерами диалекта.

```go
users, err := userMapper.Query().
    Where("age > ?", 18).
    AndWhere("is_active = ?", true).
    OrWhere("email = ?", "admin@example.com").
    OrderBy("created_at", "DESC").
    OrderBy("id").
    Limit(10).
    Offset(20).
    Find(ctx)
```

- **Локальные плейсхолдеры**: в каждом условии `?` независимы — squirrel раскладывает их в сквозную нумерацию по порядку добавления условий; условие `age BETWEEN ? AND ?` съедает два аргумента, но нумерацию с последующими условиями не сбивает
- **Валидация**: число `?` должно совпадать с числом аргументов в каждом условии — иначе `Find`/`SQL` вернут ошибку, не выполняя запрос; внутри строкового литерала экранируйте `?` как `??` (в итоговом SQL будет литеральный `?`)
- **Соединение условий**: `Where`/`AndWhere` — через AND, `OrWhere` — через OR; действует приоритет SQL (AND сильнее OR), для группировки пишите условие целиком: `Where("(a = ? OR b = ?)", x, y)`. `OrWhere` первым условием билдера — ошибка сборки: соединять через OR нечего
- **Сортировка**: `OrderBy(col)` или `OrderBy(col, "DESC")` (регистр не важен, по умолчанию ASC); повторные вызовы дополняют ORDER BY
- **Терминальные операции**:
  - `Find(ctx) ([]T, error)` — список сущностей
  - `One(ctx) (*T, error)` — первая строка или ошибка `entity not found`; `LIMIT 1` подставляется автоматически, независимо от `Limit`
  - `Count(ctx) (int, error)` — `SELECT COUNT(*)` с теми же условиями WHERE; ORDER BY/LIMIT/OFFSET игнорируются — удобно для общего размера страницы
  - `SQL() (string, []interface{}, error)` — готовый запрос и аргументы без выполнения
- **Транзакции**: `Find` выполняется через `Executor(ctx)` — внутри `WithinTx` запрос попадает в транзакцию
- **Безопасность**: подставляются только значения плейсхолдеров; текст условий и имена колонок попадают в SQL как есть — они должны приходить из кода, а не от пользователя
- Списковые выборки в IdentityMap не попадают (как и `FindAll`/`FindWhere`)

## Транзакции поверх таблиц

`Store.WithinTx` начинает транзакцию и прокладывает её через `context`: все мапперы того же Store, вызванные внутри с этим `ctx`, работают в одной транзакции — независимо от таблиц.

```go
err := store.WithinTx(ctx, func(ctx context.Context) error {
    user := &User{Name: "John", Email: "john@example.com"}
    if err := userMapper.Insert(ctx, user); err != nil {
        return err // откат транзакции
    }

    order := &Order{UserID: user.ID, Amount: 99.5, Status: "new"}
    if err := orderMapper.Insert(ctx, order); err != nil {
        return err // откат: вставка user тоже отменится
    }

    // Запросы через билдер тоже идут в транзакции
    if _, err := userMapper.Query().Where("is_active = ?", true).Count(ctx); err != nil {
        return err
    }

    return nil // коммит всей транзакции
})
```

Семантика:

- **Ошибка внутри** → `ROLLBACK`, наружу уходит ошибка в виде `transaction rolled back: <причина>` (проверяется через `errors.Is`)
- **Паника внутри** → `ROLLBACK`, паника пробрасывается дальше
- **Успех (nil)** → `COMMIT`
- **Откат** (ошибка, паника, ошибка COMMIT) очищает IdentityMap Store целиком: записи транзакции не останутся в кэше фантомами. Инвалидация консервативная — пропадают и записи, сделанные до транзакции
- **Вложенный `WithinTx`** присоединяется к внешней транзакции: отдельного BEGIN/COMMIT не создаёт, откат отвечает внешний вызов
- Ошибка `COMMIT` тоже откатывает транзакцию
- `Store.Executor(ctx)` возвращает активную транзакцию или само соединение — им же пользуются предметные запросы

Ограничение: `*sql.Tx` не безопасен для одновременного использования — не передавайте tx-`ctx` в параллельные горутины.

## Диалекты СУБД

Диалект определяет две вещи: формат плейсхолдеров в итоговом SQL и способ получить сгенерированный `id` при вставке.

| Диалект | Плейсхолдеры | Сгенерированный id |
|---|---|---|
| `datamapper.Postgres` | `$1, $2, ...` | `RETURNING id` |
| `datamapper.MySQL` | `?` | `result.LastInsertId()` |
| `datamapper.SQLite` | `?` | `result.LastInsertId()` |

Смена СУБД — один параметр:

```go
store := datamapper.NewStore(db, datamapper.MySQL)
```

Своя SQL-подобная СУБД (CockroachDB, ClickHouse через драйвер `database/sql` и т.п.) — реализация интерфейса:

```go
type CockroachDialect struct{}

func (CockroachDialect) PlaceholderFormat() sq.PlaceholderFormat { return sq.Dollar }
func (CockroachDialect) UsesReturningID() bool                   { return true }

store := datamapper.NewStore(db, CockroachDialect{})
```

Не-SQL хранилища (MongoDB, Elasticsearch) выходят за рамки `database/sql`: для них пишутся отдельные мапперы поверх того же контракта `Mapper[T]` и общего `IdentityMap` — интерфейс домена менять не придётся.

## Identity Map

IdentityMap — кэш точечных загрузок: в него попадают `FindByID`, `Insert` и `Update`, и `FindByID` отдаёт закэшированный указатель вместо запроса. Она одна на весь Store и общая для всех его мапперов; доступ — `store.IDMap()` (или `mapper.IDMap()`).

Списковые выборки (`FindAll`, `FindWhere`, `Query().Find()`, `FindWith`) идут мимо кэша и каждый раз возвращают свежие копии строк — единство экземпляра («одна строка БД = один объект в памяти») гарантируется только для точечных загрузок.

При откате транзакции `WithinTx` кэш очищается целиком — записи откатившейся транзакции не остаются фантомами (см. «Транзакции поверх таблиц»).

```go
// Первый запрос - загружает из БД
user1, _ := userMapper.FindByID(ctx, 1)

// Второй запрос - берет из кэша
user2, _ := userMapper.FindByID(ctx, 1)

// user1 и user2 - один и тот же объект
fmt.Printf("Same object: %v\n", user1 == user2)
```

### Управление кэшем

```go
idMap := store.IDMap()

size := idMap.Size()             // размер кэша
userCount := idMap.TableSize("users") // размер для конкретной таблицы
idMap.ClearTable("users")        // очистить кэш таблицы
idMap.Clear()                    // очистить весь кэш
idMap.Remove("users", 1)         // удалить конкретную сущность из кэша
```

## Предметные запросы

Всё, чего нет в BaseMapper (агрегаты, UPDATE со спецификой, проверки бизнес-правил), — это знание проекта. Добавляйте такие методы в свои мапперы через `Executor(ctx)` (учитывает транзакцию) и `IDMap()`:

```go
func (m *UserMapper) FindByEmail(ctx context.Context, email string) (*User, error) {
    // доменные методы могут пользоваться билдером
    user, err := m.Query().Where("email = ?", email).One(ctx) // LIMIT 1 подставится сам
    if err != nil {
        return nil, fmt.Errorf("user with email %s: %w", email, err)
    }
    return user, nil
}

func (m *ProductMapper) UpdateStock(ctx context.Context, productID uint, newStock int) error {
    // «сырой» SQL - знание проекта; он привязан к диалекту (здесь Postgres: $1, $2)
    query := "UPDATE products SET stock = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2"
    if _, err := m.Executor(ctx).ExecContext(ctx, query, newStock, productID); err != nil {
        return err
    }
    m.IDMap().Remove("products", productID) // инвалидация кэша
    return nil
}
```

## Структура проекта

```
datamapper/
├── doc.go                   # Документация пакета
├── store.go                 # Store: соединение, диалект, транзакции WithinTx
├── dialect.go               # Dialect: Postgres / MySQL / SQLite
├── mapper.go                # Mapper[T] и BaseMapper[T]: CRUD через squirrel
├── query.go                 # QueryBuilder: коннектор к squirrel
├── find_with.go             # ChildLoader / DBLoader / FindWith: батч-загрузка связей
├── identity_map.go          # Identity Map: кэш точечных загрузок
├── entity.go                # Необязательная базовая структура Entity
├── identity_map_test.go     # Тесты Identity Map
├── mapper_test.go           # Тесты BaseMapper
├── query_test.go            # Тесты QueryBuilder
├── find_with_test.go        # Тесты FindWith и DBLoader
├── tx_test.go               # Тесты транзакций
├── custom_mapper_test.go    # Пример: мапперы, определённые проектом-потребителем
└── README.md                # Документация
```

## Тесты

Тесты используют `go-sqlmock` и не требуют запущенной базы данных:

```bash
go test -race ./
```

`custom_mapper_test.go` — живой пример: проект определяет свои сущности (Product, Order) и мапперы с предметными запросами, имея в пакете только универсальное ядро. `tx_test.go` проверяет, что транзакция охватывает несколько таблиц и откатывается при ошибке и при панике.

## Конвенции

- **Имя таблицы**: Указывается при создании маппера
- **Имя колонки**: Через тег `db:"column_name"`; без тега — имя поля в lower_case
- **ID**: Сущность должна иметь поле, отображаемое на колонку `id` (тип `uint`): поле `ID` (или встроенный `Entity`), либо любое своё поле с тегом `db:"id"` (например, `Key uint \`db:"id"\``). При вставке с нулевым ID колонка не передаётся — id генерирует БД и возвращается через `RETURNING id` (Postgres) или `LastInsertId` (MySQL, SQLite)
- **Встроенные структуры**: Разворачиваются рекурсивно — `Entity` внутри сущности даёт колонки `id, created_at, updated_at`
- **Плейсхолдеры**: В `QueryBuilder` и `FindWhere` — всегда `?`, диалект раскладывает сам; «сырой» SQL предметных методов пишется на диалекте проекта
- **Timestamps**: Пакет проставляет сам: `Insert` — `created_at` (если нулевая) и `updated_at`, `Update` — только `updated_at`. Поля могут отсутствовать — тогда пакет их не трогает; UPDATE-методы доменных мапперов могут ставить `CURRENT_TIMESTAMP` на стороне БД, как и раньше
- **Сканирование**: `SELECT *` читается по именам колонок: колонка → поле с тем же db-тегом (или lower-case именем поля). Порядок колонок в таблице не важен; колонки результата без пары в структуре отбрасываются, поля структуры без колонки в результате остаются нулевыми

## Преимущества DataMapper

1. **Четкое разделение слоев**: Бизнес-логика отделена от логики доступа к данным
2. **Тестируемость**: Легко мокать мапперы для unit-тестов
3. **Гибкость**: Можно менять реализацию хранения без изменения сущностей
4. **Кэширование**: Identity Map предотвращает избыточные запросы
5. **Подменяемость хранилища**: Домен зависит от интерфейса `Mapper[T]`, а не от SQL

## Ограничения

- Нужно создавать маппер для каждой сущности
- Пакет покрывает SQL-СУБД через `database/sql`; для MongoDB, Elasticsearch и других не-SQL хранилищ нужен свой маппер поверх `Mapper[T]` и `IdentityMap`
- Unit of Work не входит в пакет: откат транзакции очищает IdentityMap целиком, а не избирательно; точечная инвалидация — `Remove`/`ClearTable` в доменных методах
- Синтаксис диалекта MySQL/SQLite проверен на уровне генерации SQL, не на живой БД — тесты гоняются на Postgres-диалекте

## Поддерживаемые базы данных

Через интерфейс `Dialect` и стандартный `database/sql` — любые SQL-СУБД с драйверами:
- PostgreSQL (github.com/lib/pq) — готовый диалект
- MySQL (github.com/go-sql-driver/mysql) — готовый диалект
- SQLite (modernc.org/sqlite, github.com/mattn/go-sqlite3) — готовый диалект
- CockroachDB, ClickHouse и другие SQL-подобные — свой `Dialect` (плейсхолдеры + стратегия id)

## Лицензия

MIT License
