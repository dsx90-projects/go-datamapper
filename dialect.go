package datamapper

import sq "github.com/Masterminds/squirrel"

// Dialect — единственное место, где пакет знает о различиях SQL-СУБД:
// формат плейсхолдеров и способ получить сгенерированный id. Пакет
// поставляет готовые Postgres, MySQL и SQLite; для другой SQL-подобной
// базы реализуйте интерфейс сами — остальной код пакета от диалекта
// больше ничего не знает.
type Dialect interface {
	// PlaceholderFormat — формат плейсхолдеров в итоговом SQL:
	// $1, $2... (Postgres) или ? (MySQL, SQLite). Условия в билдере
	// всегда пишутся с ?, формат подставляет диалект
	PlaceholderFormat() sq.PlaceholderFormat

	// UsesReturningID — true, если сгенерированный id возвращается
	// через RETURNING (Postgres); false — берётся из
	// result.LastInsertId() (MySQL, SQLite)
	UsesReturningID() bool
}

type postgresDialect struct{}

func (postgresDialect) PlaceholderFormat() sq.PlaceholderFormat { return sq.Dollar }
func (postgresDialect) UsesReturningID() bool                   { return true }

type mysqlDialect struct{}

func (mysqlDialect) PlaceholderFormat() sq.PlaceholderFormat { return sq.Question }
func (mysqlDialect) UsesReturningID() bool                   { return false }

type sqliteDialect struct{}

func (sqliteDialect) PlaceholderFormat() sq.PlaceholderFormat { return sq.Question }
func (sqliteDialect) UsesReturningID() bool                   { return false }

// Готовые диалекты
var (
	Postgres Dialect = postgresDialect{}
	MySQL    Dialect = mysqlDialect{}
	SQLite   Dialect = sqliteDialect{}
)
