package datamapper

import (
	"context"
	"database/sql"
	"fmt"
)

// Executor — обобщает *sql.DB и *sql.Tx: мапперы выполняют запросы
// через него и потому прозрачно работают и вне транзакции, и внутри неё.
type Executor interface {
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
}

// txKey — ключ context.Context, под которым WithinTx кладёт транзакцию
type txKey struct{}

// Store — точка входа пакета: соединение с БД, диалект и общий IdentityMap.
// Один Store обслуживает мапперы всех таблиц проекта; транзакции, начатые
// через WithinTx, видны всем мапперам этого Store.
//
// Для не-SQL хранилищ (Mongo, Elasticsearch) Store не подходит — для них
// пишутся отдельные мапперы поверх того же Mapper[T] и IdentityMap.
type Store struct {
	db      *sql.DB
	dialect Dialect
	idMap   *IdentityMap
}

// NewStore создает хранилище поверх открытого соединения с выбранной
// СУБД (dialect определяет генерацию SQL)
func NewStore(db *sql.DB, dialect Dialect) *Store {
	return &Store{db: db, dialect: dialect, idMap: NewIdentityMap()}
}

// Dialect возвращает диалект хранилища
func (s *Store) Dialect() Dialect { return s.dialect }

// IDMap возвращает общий IdentityMap всех мапперов Store
func (s *Store) IDMap() *IdentityMap { return s.idMap }

// DB возвращает исходное соединение — для задач вне модели пакета
// (миграции и т.п.). Внимание: запросы через DB() не видят начатую
// транзакцию — внутри WithinTx используйте Executor(ctx)
func (s *Store) DB() *sql.DB { return s.db }

// Executor возвращает исполнитель для запросов: активную транзакцию,
// если она начата WithinTx в этом ctx, иначе само соединение
func (s *Store) Executor(ctx context.Context) Executor {
	if tx, ok := ctx.Value(txKey{}).(Executor); ok {
		return tx
	}
	return s.db
}

// WithinTx выполняет fn внутри транзакции. Все мапперы того же Store,
// вызванные из fn через переданный ctx, работают в одной транзакции —
// в том числе с разными таблицами.
//
// Если fn вернула ошибку или запаниковала — транзакция откатывается
// (паника пробрасывается дальше), иначе коммитится. Вложенный вызов
// WithinTx присоединяется к внешней транзакции: коммит и откат —
// ответственность внешнего вызова.
//
// Откат (ошибка, паника, ошибка COMMIT) очищает IdentityMap Store
// целиком: записи, сделанные в откатившейся транзакции, не остались бы
// в кэше фантомами. Инвалидация консервативная — пропадают и записи,
// сделанные до транзакции.
//
// Один ctx (и его производные) нельзя передавать в параллельные
// горутины: *sql.Tx не безопасен для одновременного использования.
func (s *Store) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	// Уже в транзакции — выполняем fn как есть
	if _, inTx := ctx.Value(txKey{}).(Executor); inTx {
		return fn(ctx)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	ctx = context.WithValue(ctx, txKey{}, Executor(tx))

	committed := false
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			s.idMap.Clear()
			panic(r)
		}
		if !committed {
			_ = tx.Rollback()
			s.idMap.Clear()
		}
	}()

	if err := fn(ctx); err != nil {
		return fmt.Errorf("transaction rolled back: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("transaction commit: %w", err)
	}
	committed = true
	return nil
}
