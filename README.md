# Go DataMapper

Универсальная реализация паттерна DataMapper на Go. Пакет не знает ничего о предметной области проекта: сущности и предметные запросы определяет сам проект-потребитель. В пакете — только механизм отображения структур на таблицы базы данных.

## Особенности

- **Разделение ответственности**: Сущности (entities) содержат только данные, мапперы (mappers) - только логику доступа к БД
- **Универсальность**: Никаких доменных типов — `BaseMapper[T]` работает с любой структурой проекта
- **Identity Map**: Кэширование загруженных сущностей для предотвращения дублирования
- **Generic BaseMapper**: Базовый маппер с универсальными CRUD операциями
- **Расширяемость**: Предметные запросы проект добавляет поверх `BaseMapper[T]` в своих мапперах

## Установка

```bash
go get github.com/lib/pq # для PostgreSQL
# или другой драйвер базы данных
```

## Быстрый старт

### 1. Инициализация подключения

```go
import (
    "database/sql"
    "github.com/lib/pq"
    "yourproject/datamapper"
)

func main() {
    db, err := sql.Open("postgres", "user=postgres dbname=test sslmode=disable")
    if err != nil {
        log.Fatal(err)
    }
    defer db.Close()

    // Создаем Identity Map для кэширования
    idMap := datamapper.NewIdentityMap()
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

func NewUserMapper(db *sql.DB, idMap *datamapper.IdentityMap) *UserMapper {
    return &UserMapper{
        BaseMapper: datamapper.NewBaseMapper[User](db, "users", idMap),
    }
}

userMapper := NewUserMapper(db, idMap)
```

### 4. CRUD операции

#### Создание записи

```go
user := &User{
    Name:     "John Doe",
    Email:    "john@example.com",
    Age:      30,
    IsActive: true,
}
err := userMapper.Insert(user)
fmt.Printf("User created with ID: %d\n", user.ID)
```

#### Поиск по ID

```go
user, err := userMapper.FindByID(1)
if err != nil {
    log.Fatal(err)
}
fmt.Printf("Found user: %s\n", user.Name)
```

#### Обновление записи

```go
user.Name = "John Smith"
err := userMapper.Update(user)
```

#### Удаление записи

```go
err := userMapper.Delete(1)
```

#### Поиск всех записей

```go
users, err := userMapper.FindAll()
fmt.Printf("Found %d users\n", len(users))
```

#### Поиск с условием

```go
users, err := userMapper.FindWhere("age > $1 AND is_active = $2", 25, true)
```

## Identity Map

Identity Map кэширует загруженные сущности для предотвращения дублирования и избыточных запросов.

### Использование Identity Map

```go
idMap := datamapper.NewIdentityMap()
userMapper := NewUserMapper(db, idMap)

// Первый запрос - загружает из БД
user1, _ := userMapper.FindByID(1)

// Второй запрос - берет из кэша
user2, _ := userMapper.FindByID(1)

// user1 и user2 - один и тот же объект
fmt.Printf("Same object: %v\n", user1 == user2)
```

### Управление кэшем

```go
// Получить размер кэша
size := idMap.Size()

// Получить размер для конкретной таблицы
userCount := idMap.TableSize("users")

// Очистить кэш для конкретной таблицы
idMap.ClearTable("users")

// Очистить весь кэш
idMap.Clear()

// Удалить конкретную сущность из кэша
idMap.Remove("users", 1)
```

## Предметные запросы

Всё, чего нет в BaseMapper (агрегаты, UPDATE со спецификой, проверки бизнес-правил), — это знание проекта. Добавляйте такие методы в свои мапперы через `DB()` и `IDMap()`:

```go
func (m *UserMapper) FindByEmail(email string) (*User, error) {
    users, err := m.FindWhere("email = $1", email)
    if err != nil {
        return nil, err
    }
    if len(users) == 0 {
        return nil, fmt.Errorf("user with email %s not found", email)
    }
    return &users[0], nil
}

func (m *UserMapper) CountActive() (int, error) {
    var count int
    err := m.DB().QueryRow(
        "SELECT COUNT(*) FROM users WHERE is_active = $1", true,
    ).Scan(&count)
    return count, err
}

func (m *ProductMapper) UpdateStock(productID uint, newStock int) error {
    if _, err := m.DB().Exec(
        "UPDATE products SET stock = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2",
        newStock, productID,
    ); err != nil {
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
├── mapper.go                # Универсальное ядро: Mapper[T] и BaseMapper[T]
├── identity_map.go          # Identity Map для кэширования
├── entity.go                # Необязательная базовая структура Entity
├── identity_map_test.go     # Тесты Identity Map
├── mapper_test.go           # Тесты BaseMapper
├── custom_mapper_test.go    # Пример: мапперы, определённые проектом-потребителем
└── README.md                # Документация
```

## Тесты

Тесты используют `go-sqlmock` и не требуют запущенной базы данных:

```bash
go test -race ./datamapper/
```

`custom_mapper_test.go` — живой пример: проект определяет свои сущности (Product, Order) и мапперы с предметными запросами, имея в пакете только универсальное ядро.

## Конвенции

- **Имя таблицы**: Указывается при создании маппера
- **Имя колонки**: Указывается через тег `db:"column_name"`; без тега — имя поля в lower_case
- **ID**: Сущность должна иметь экспортируемое поле `ID uint` (или встраивать `Entity`); колонка — `id`. При вставке с нулевым ID не передаётся в INSERT — генерируется БД и возвращается через `RETURNING id`
- **Встроенные структуры**: Разворачиваются рекурсивно — `Entity` внутри сущности даёт колонки `id, created_at, updated_at`
- **Timestamps**: created_at и updated_at берутся из структуры; UPDATE-методы доменных мапперов ставят CURRENT_TIMESTAMP на стороне БД

## Преимущества DataMapper

1. **Четкое разделение слоев**: Бизнес-логика отделена от логики доступа к данным
2. **Тестируемость**: Легко мокать мапперы для unit-тестов
3. **Гибкость**: Можно менять реализацию хранения без изменения сущностей
4. **Кэширование**: Identity Map предотвращает избыточные запросы

## Ограничения

- Нужно создавать маппер для каждой сущности
- Текущая реализация поддерживает только PostgreSQL синтаксис placeholder ($1, $2, ...)

## Поддерживаемые базы данных

Библиотека использует стандартный `database/sql`, поэтому поддерживает любые базы данных с драйверами:
- PostgreSQL (github.com/lib/pq)
- MySQL (github.com/go-sql-driver/mysql)
- SQLite (github.com/mattn/go-sqlite3)
- И другие

## Лицензия

MIT License
