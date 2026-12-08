package datamapper_test

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"test/datamapper"
)

var testTime = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

// User — тестовая сущность: проект-потребитель определяет свои
// структуры сам, пакет не содержит никаких доменных типов
type User struct {
	datamapper.Entity
	Name     string `db:"name"`
	Email    string `db:"email"`
	Age      int    `db:"age"`
	IsActive bool   `db:"is_active"`
}

// userColumns — порядок колонок совпадает с порядком полей User
// (встроенная Entity разворачивается: id, created_at, updated_at, затем остальные)
var userColumns = []string{"id", "created_at", "updated_at", "name", "email", "age", "is_active"}

func userRow(id uint, name, email string, age int, active bool) []driver.Value {
	return []driver.Value{
		int64(id), testTime, testTime, name, email, int64(age), active,
	}
}

func newTestDB(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db, mock
}

func newUserMapper(t *testing.T) (*datamapper.BaseMapper[User], *datamapper.IdentityMap, sqlmock.Sqlmock) {
	t.Helper()
	db, mock := newTestDB(t)
	idMap := datamapper.NewIdentityMap()
	return datamapper.NewBaseMapper[User](db, "users", idMap), idMap, mock
}

func expectNoMoreQueries(t *testing.T, mock sqlmock.Sqlmock) {
	t.Helper()
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("ожидания по SQL не выполнены: %v", err)
	}
}

func TestBaseMapperFindByIDQueriesOnce(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE id = $1")).
		WithArgs(1).
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(1, "John", "john@example.com", 30, true)...))

	first, err := mapper.FindByID(1)
	if err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	if first.Name != "John" || first.Email != "john@example.com" || first.Age != 30 || !first.IsActive {
		t.Errorf("неверно отсканированы поля: %+v", first)
	}
	if first.ID != 1 {
		t.Errorf("ID = %d, ожидалось 1 (встроенная Entity)", first.ID)
	}

	// Второй вызов берёт из IdentityMap: новых SQL-ожиданий нет
	second, err := mapper.FindByID(1)
	if err != nil {
		t.Fatalf("FindByID из кэша: %v", err)
	}
	if first != second {
		t.Error("IdentityMap должен возвращать тот же указатель")
	}

	expectNoMoreQueries(t, mock)
}

func TestBaseMapperFindByIDPopulatesIdentityMap(t *testing.T) {
	mapper, idMap, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE id = $1")).
		WithArgs(5).
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(5, "Alice", "alice@example.com", 25, true)...))

	if _, err := mapper.FindByID(5); err != nil {
		t.Fatalf("FindByID: %v", err)
	}

	cached, found := idMap.Get("users", 5)
	if !found {
		t.Fatal("после FindByID сущность должна оказаться в IdentityMap")
	}
	if _, ok := cached.(*User); !ok {
		t.Errorf("в кэше лежит %T, ожидалась *User", cached)
	}
}

func TestBaseMapperFindByIDNotFound(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE id = $1")).
		WithArgs(999).
		WillReturnError(sql.ErrNoRows)

	_, err := mapper.FindByID(999)
	if err == nil || err.Error() != "entity not found" {
		t.Errorf("err = %v, ожидалось \"entity not found\"", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperInsert(t *testing.T) {
	mapper, idMap, mock := newUserMapper(t)

	// Нулевой ID не входит в INSERT — его сгенерирует БД
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (created_at, updated_at, name, email, age, is_active) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John Doe", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)))

	user := &User{Name: "John Doe", Email: "john@example.com", Age: 30, IsActive: true}
	if err := mapper.Insert(user); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if user.ID != 42 {
		t.Errorf("после Insert ID = %d, ожидалось 42 (RETURNING id)", user.ID)
	}
	cached, found := idMap.Get("users", 42)
	if !found || cached != interface{}(user) {
		t.Error("после Insert сущность должна быть в IdentityMap под своим указателем")
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperInsertWithExistingIDKeepsIDColumn(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (id, created_at, updated_at, name, email, age, is_active) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id")).
		WithArgs(42, sqlmock.AnyArg(), sqlmock.AnyArg(), "John", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)))

	user := &User{Name: "John", Email: "john@example.com", Age: 30, IsActive: true}
	user.ID = 42
	if err := mapper.Insert(user); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperUpdate(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE users SET created_at = $1, updated_at = $2, name = $3, email = $4, age = $5, is_active = $6 WHERE id = $7")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John Smith", "john@example.com", 31, true, 7).
		WillReturnResult(sqlmock.NewResult(0, 1))

	user := &User{Name: "John Smith", Email: "john@example.com", Age: 31, IsActive: true}
	user.ID = 7
	if err := mapper.Update(user); err != nil {
		t.Fatalf("Update: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperUpdateWithoutID(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	err := mapper.Update(&User{Name: "no id"})
	if err == nil || err.Error() != "cannot update entity without ID" {
		t.Errorf("err = %v, ожидалось \"cannot update entity without ID\"", err)
	}
	expectNoMoreQueries(t, mock) // SQL выполняться не должен
}

func TestBaseMapperDelete(t *testing.T) {
	mapper, idMap, mock := newUserMapper(t)

	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM users WHERE id = $1")).
		WithArgs(7).
		WillReturnResult(sqlmock.NewResult(0, 1))

	idMap.Set("users", 7, &User{})

	if err := mapper.Delete(7); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, found := idMap.Get("users", 7); found {
		t.Error("после Delete сущность должна быть удалена из IdentityMap")
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperFindAll(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users")).
		WillReturnRows(sqlmock.NewRows(userColumns).
			AddRow(userRow(1, "John", "john@example.com", 30, true)...).
			AddRow(userRow(2, "Alice", "alice@example.com", 25, false)...))

	users, err := mapper.FindAll()
	if err != nil {
		t.Fatalf("FindAll: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("len(users) = %d, ожидалось 2", len(users))
	}
	if users[0].Name != "John" || users[1].Name != "Alice" || users[1].IsActive {
		t.Errorf("неверно отсканированы строки: %+v", users)
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperFindAllEmpty(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users")).
		WillReturnRows(sqlmock.NewRows(userColumns))

	users, err := mapper.FindAll()
	if err != nil {
		t.Fatalf("FindAll: %v", err)
	}
	if users != nil && len(users) != 0 {
		t.Errorf("ожидался пустой срез, получено %d элементов", len(users))
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperFindWhere(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE age > $1")).
		WithArgs(18).
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(1, "John", "john@example.com", 30, true)...))

	users, err := mapper.FindWhere("age > $1", 18)
	if err != nil {
		t.Fatalf("FindWhere: %v", err)
	}
	if len(users) != 1 || users[0].Age != 30 {
		t.Errorf("неверный результат FindWhere: %+v", users)
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperDBErrorPropagates(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	dbErr := errors.New("connection refused")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users")).
		WillReturnError(dbErr)

	if _, err := mapper.FindAll(); !errors.Is(err, dbErr) {
		t.Errorf("ошибка БД должна пробрасываться, получено: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperGetTableName(t *testing.T) {
	mapper, _, _ := newUserMapper(t)
	if got := mapper.GetTableName(); got != "users" {
		t.Errorf("GetTableName = %q, ожидалось \"users\"", got)
	}
}

// Проверяем, что Mapper[T] реализован указателем BaseMapper
func TestBaseMapperImplementsMapperInterface(t *testing.T) {
	db, _ := newTestDB(t)
	var _ datamapper.Mapper[User] = datamapper.NewBaseMapper[User](db, "users", datamapper.NewIdentityMap())
}
