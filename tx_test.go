package datamapper_test

// Тесты транзакций: WithinTx объединяет мапперы разных таблиц в одну
// транзакцию; ошибка или паника внутри откатывает всё, успех коммитит.

import (
	"context"
	"database/sql/driver"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/dsx90-projects/go-datamapper"
)

func orderInsertExpect(mock sqlmock.Sqlmock, userID, orderID int64, amount float64) {
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO orders (created_at,updated_at,user_id,amount,status) VALUES ($1,$2,$3,$4,$5) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), userID, amount, "new").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(orderID))
}

func TestWithinTxCommitsAcrossTables(t *testing.T) {
	store, mock := newTestStore(t)
	users := datamapper.NewBaseMapper[User](store, "users")
	orders := datamapper.NewBaseMapper[Order](store, "orders")

	// Одна транзакция на оба маппера: один BEGIN, оба INSERT, один COMMIT
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (created_at,updated_at,name,email,age,is_active) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	orderInsertExpect(mock, 1, 7, 99.5)
	mock.ExpectCommit()

	err := store.WithinTx(context.Background(), func(ctx context.Context) error {
		user := &User{Name: "John", Email: "john@example.com", Age: 30, IsActive: true}
		if err := users.Insert(ctx, user); err != nil {
			return err
		}
		order := &Order{UserID: user.ID, Amount: 99.5, Status: "new"}
		if err := orders.Insert(ctx, order); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithinTx: %v", err)
	}
	if users.IDMap() != orders.IDMap() {
		t.Error("мапперы одного Store должны делить IdentityMap")
	}
	expectNoMoreQueries(t, mock)
}

func TestWithinTxRollsBackOnError(t *testing.T) {
	store, mock := newTestStore(t)
	users := datamapper.NewBaseMapper[User](store, "users")
	orders := datamapper.NewBaseMapper[Order](store, "orders")

	dbErr := errors.New("duplicate key")
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (created_at,updated_at,name,email,age,is_active) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	// Второй INSERT падает — вся транзакция должна откатиться
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO orders (created_at,updated_at,user_id,amount,status) VALUES ($1,$2,$3,$4,$5) RETURNING id")).
		WillReturnError(dbErr)
	mock.ExpectRollback()

	txErr := store.WithinTx(context.Background(), func(ctx context.Context) error {
		user := &User{Name: "John", Email: "john@example.com", Age: 30, IsActive: true}
		if err := users.Insert(ctx, user); err != nil {
			return err
		}
		order := &Order{UserID: user.ID, Amount: 99.5, Status: "new"}
		return orders.Insert(ctx, order)
	})
	if txErr == nil {
		t.Fatal("ожидалась ошибка транзакции")
	}
	if !errors.Is(txErr, dbErr) {
		t.Errorf("ошибка БД должна пробрасываться из транзакции, получено: %v", txErr)
	}
	if !regexp.MustCompile(`transaction rolled back`).MatchString(txErr.Error()) {
		t.Errorf("ошибка должна сообщать об откате: %v", txErr)
	}
	expectNoMoreQueries(t, mock)
}

func TestWithinTxRollsBackOnPanic(t *testing.T) {
	store, mock := newTestStore(t)
	users := datamapper.NewBaseMapper[User](store, "users")

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (created_at,updated_at,name,email,age,is_active) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	mock.ExpectRollback()

	defer func() {
		if r := recover(); r == nil {
			t.Error("паника должна пробрасываться дальше после отката")
		}
		expectNoMoreQueries(t, mock)
	}()

	_ = store.WithinTx(context.Background(), func(ctx context.Context) error {
		user := &User{Name: "John", Email: "john@example.com", Age: 30, IsActive: true}
		if err := users.Insert(ctx, user); err != nil {
			return err
		}
		panic("код внутри упал")
	})
}

func TestWithinTxQueryAndDelete(t *testing.T) {
	// Чтение через QueryBuilder и Delete внутри транзакции тоже идут по tx
	store, mock := newTestStore(t)
	users := datamapper.NewBaseMapper[User](store, "users")

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE age > $1 AND is_active = $2 ORDER BY id ASC LIMIT 5")).
		WithArgs(18, true).
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(2, "Alice", "alice@example.com", 25, true)...))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM users WHERE id = $1")).
		WithArgs(2).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := store.WithinTx(context.Background(), func(ctx context.Context) error {
		stale, err := users.Query().
			Where("age > ?", 18).
			AndWhere("is_active = ?", true).
			OrderBy("id").
			Limit(5).
			Find(ctx)
		if err != nil {
			return err
		}
		for _, u := range stale {
			if err := users.Delete(ctx, u.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithinTx: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestWithinTxNestedJoinsOuter(t *testing.T) {
	store, mock := newTestStore(t)
	users := datamapper.NewBaseMapper[User](store, "users")
	orders := datamapper.NewBaseMapper[Order](store, "orders")

	// Вложенный WithinTx не начинает вторую транзакцию: один BEGIN/COMMIT.
	// Порядок вставок: заказ — из внутреннего блока, юзер — из внешнего
	mock.ExpectBegin()
	orderInsertExpect(mock, 1, 7, 10.0)
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (created_at,updated_at,name,email,age,is_active) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	mock.ExpectCommit()

	outerErr := store.WithinTx(context.Background(), func(ctx context.Context) error {
		innerErr := store.WithinTx(ctx, func(ctx context.Context) error {
			order := &Order{UserID: 1, Amount: 10.0, Status: "new"}
			return orders.Insert(ctx, order)
		})
		if innerErr != nil {
			return innerErr
		}
		user := &User{Name: "John", Email: "john@example.com", Age: 30, IsActive: true}
		return users.Insert(ctx, user)
	})
	if outerErr != nil {
		t.Fatalf("WithinTx: %v", outerErr)
	}
	expectNoMoreQueries(t, mock)
}

func TestWithinTxNestedInnerErrorRollsBackAll(t *testing.T) {
	store, mock := newTestStore(t)
	orders := datamapper.NewBaseMapper[Order](store, "orders")

	dbErr := errors.New("constraint violated")
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO orders (created_at,updated_at,user_id,amount,status) VALUES ($1,$2,$3,$4,$5) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), driver.Value(int64(1)), 10.0, "new").
		WillReturnError(dbErr)
	mock.ExpectRollback()

	outerErr := store.WithinTx(context.Background(), func(ctx context.Context) error {
		if err := store.WithinTx(ctx, func(ctx context.Context) error {
			order := &Order{UserID: 1, Amount: 10.0, Status: "new"}
			return orders.Insert(ctx, order)
		}); err != nil {
			return err
		}
		return errors.New("этот код не должен выполниться")
	})
	if !errors.Is(outerErr, dbErr) {
		t.Errorf("ошибка внутреннего вызова должна проброситься наружу, получено: %v", outerErr)
	}
	expectNoMoreQueries(t, mock)
}

// Откат транзакции очищает IdentityMap Store целиком: записи,
// сделанные в откатившейся транзакции, не остаются фантомами
func TestWithinTxRollbackClearsIdentityMap(t *testing.T) {
	store, mock := newTestStore(t)
	users := datamapper.NewBaseMapper[User](store, "users")

	// Запись в кэше ещё до транзакции
	store.IDMap().Set("users", 5, &User{Name: "pre-tx"})

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (created_at,updated_at,name,email,age,is_active) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "Temp", "temp@example.com", 1, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9)))
	mock.ExpectRollback()

	err := store.WithinTx(context.Background(), func(ctx context.Context) error {
		temp := &User{Name: "Temp", Email: "temp@example.com", Age: 1, IsActive: true}
		if err := users.Insert(ctx, temp); err != nil {
			return err
		}
		return errors.New("что-то пошло не так")
	})
	if err == nil {
		t.Fatal("ожидалась ошибка транзакции")
	}

	if _, found := store.IDMap().Get("users", 9); found {
		t.Error("откат должен убрать из кэша сущность, вставленную в транзакции")
	}
	if _, found := store.IDMap().Get("users", 5); found {
		t.Error("откат очищает кэш целиком, включая записи до транзакции")
	}
	if store.IDMap().Size() != 0 {
		t.Errorf("после отката кэш должен быть пуст, осталось %d записей", store.IDMap().Size())
	}
	expectNoMoreQueries(t, mock)
}

func TestStoreExecutorOutsideTxUsesDB(t *testing.T) {
	// Вне транзакции запросы идут напрямую через соединение — BEGIN не ожидается
	store, mock := newTestStore(t)
	users := datamapper.NewBaseMapper[User](store, "users")

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE id = $1")).
		WithArgs(3).
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(3, "Ann", "ann@example.com", 20, true)...))

	if _, err := users.FindByID(context.Background(), 3); err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	expectNoMoreQueries(t, mock)
}
