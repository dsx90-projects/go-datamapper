package datamapper_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/dsx90-projects/go-datamapper"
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

// newTestStore — Store на Postgres-диалекте
func newTestStore(t *testing.T) (*datamapper.Store, sqlmock.Sqlmock) {
	t.Helper()
	db, mock := newTestDB(t)
	return datamapper.NewStore(db, datamapper.Postgres), mock
}

func newUserMapper(t *testing.T) (*datamapper.BaseMapper[User], *datamapper.IdentityMap, sqlmock.Sqlmock) {
	t.Helper()
	store, mock := newTestStore(t)
	return datamapper.NewBaseMapper[User](store, "users"), store.IDMap(), mock
}

func expectNoMoreQueries(t *testing.T, mock sqlmock.Sqlmock) {
	t.Helper()
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("ожидания по SQL не выполнены: %v", err)
	}
}

func TestBaseMapperFindByIDQueriesOnce(t *testing.T) {
	mapper, _, mock := newUserMapper(t)
	ctx := context.Background()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE id = $1")).
		WithArgs(1).
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(1, "John", "john@example.com", 30, true)...))

	first, err := mapper.FindByID(ctx, 1)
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
	second, err := mapper.FindByID(ctx, 1)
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

	if _, err := mapper.FindByID(context.Background(), 5); err != nil {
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

	_, err := mapper.FindByID(context.Background(), 999)
	if err == nil || err.Error() != "entity not found" {
		t.Errorf("err = %v, ожидалось \"entity not found\"", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperInsert(t *testing.T) {
	mapper, idMap, mock := newUserMapper(t)

	// Нулевой ID не входит в INSERT — его сгенерирует БД (RETURNING id у Postgres)
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (created_at,updated_at,name,email,age,is_active) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John Doe", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)))

	user := &User{Name: "John Doe", Email: "john@example.com", Age: 30, IsActive: true}
	if err := mapper.Insert(context.Background(), user); err != nil {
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
		"INSERT INTO users (id,created_at,updated_at,name,email,age,is_active) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id")).
		WithArgs(42, sqlmock.AnyArg(), sqlmock.AnyArg(), "John", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)))

	user := &User{Name: "John", Email: "john@example.com", Age: 30, IsActive: true}
	user.ID = 42
	if err := mapper.Insert(context.Background(), user); err != nil {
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
	if err := mapper.Update(context.Background(), user); err != nil {
		t.Fatalf("Update: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperUpdateWithoutID(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	err := mapper.Update(context.Background(), &User{Name: "no id"})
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

	if err := mapper.Delete(context.Background(), 7); err != nil {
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

	users, err := mapper.FindAll(context.Background())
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

	users, err := mapper.FindAll(context.Background())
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

	// Условие пишется с ? — Postgres-диалект разложил в $1
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE age > $1")).
		WithArgs(18).
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(1, "John", "john@example.com", 30, true)...))

	users, err := mapper.FindWhere(context.Background(), "age > ?", 18)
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

	if _, err := mapper.FindAll(context.Background()); !errors.Is(err, dbErr) {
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
	store, _ := newTestStore(t)
	var _ datamapper.Mapper[User] = datamapper.NewBaseMapper[User](store, "users")
}

// Порядок колонок результата не обязан совпадать с порядком полей
// структуры; колонка без пары в структуре (phone) отбрасывается
func TestScanMapsColumnsByName(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	shuffled := []string{"phone", "is_active", "email", "age", "name", "updated_at", "created_at", "id"}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE id = $1")).
		WithArgs(9).
		WillReturnRows(sqlmock.NewRows(shuffled).
			AddRow("+7 900 000-00-00", false, "john@example.com", int64(30), "John", testTime, testTime, int64(9)))

	user, err := mapper.FindByID(context.Background(), 9)
	if err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	if user.ID != 9 || user.Name != "John" || user.Email != "john@example.com" || user.Age != 30 || user.IsActive {
		t.Errorf("колонки сопоставлены с полями неверно: %+v", user)
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperInsertSetsTimestamps(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (created_at,updated_at,name,email,age,is_active) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))

	user := &User{Name: "John", Email: "john@example.com", Age: 30, IsActive: true}
	if err := mapper.Insert(context.Background(), user); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if user.CreatedAt.IsZero() {
		t.Error("Insert должен сам проставить created_at")
	}
	if user.UpdatedAt.IsZero() {
		t.Error("Insert должен сам проставить updated_at")
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperInsertKeepsPresetCreatedAt(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO users (created_at,updated_at,name,email,age,is_active) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John", "john@example.com", 30, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))

	created := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	user := &User{Name: "John", Email: "john@example.com", Age: 30, IsActive: true}
	user.CreatedAt = created

	if err := mapper.Insert(context.Background(), user); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if !user.CreatedAt.Equal(created) {
		t.Errorf("Insert не должен перезаписывать заданную created_at: %v", user.CreatedAt)
	}
	if user.UpdatedAt.IsZero() {
		t.Error("updated_at должен быть проставлен даже при заданной created_at")
	}
	expectNoMoreQueries(t, mock)
}

func TestBaseMapperUpdateTouchesUpdatedAtOnly(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE users SET created_at = $1, updated_at = $2, name = $3, email = $4, age = $5, is_active = $6 WHERE id = $7")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "John Smith", "john@example.com", 31, true, 7).
		WillReturnResult(sqlmock.NewResult(0, 1))

	user := &User{Name: "John Smith", Email: "john@example.com", Age: 31, IsActive: true}
	user.ID = 7

	if err := mapper.Update(context.Background(), user); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if user.UpdatedAt.IsZero() {
		t.Error("Update должен сам проставить updated_at")
	}
	if !user.CreatedAt.IsZero() {
		t.Error("Update не должен трогать created_at")
	}
	expectNoMoreQueries(t, mock)
}

// KeyedThing — сущность без встраивания Entity: колонку id отображает
// поле с нестандартным именем через тег db:"id"
type KeyedThing struct {
	Key  uint   `db:"id"`
	Name string `db:"name"`
}

// ID ищется по колонке id (db-тег), а не по имени поля ID
func TestBaseMapperRespectsCustomIDField(t *testing.T) {
	store, mock := newTestStore(t)
	things := datamapper.NewBaseMapper[KeyedThing](store, "things")

	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO things (name) VALUES ($1) RETURNING id")).
		WithArgs("lamp").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)))

	thing := &KeyedThing{Name: "lamp"}
	if err := things.Insert(context.Background(), thing); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if thing.Key != 42 {
		t.Errorf(`ID должен попасть в поле Key с тегом db:"id": %d`, thing.Key)
	}

	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE things SET name = $1 WHERE id = $2")).
		WithArgs("lamp v2", 42).
		WillReturnResult(sqlmock.NewResult(0, 1))

	thing.Name = "lamp v2"
	if err := things.Update(context.Background(), thing); err != nil {
		t.Fatalf("Update: %v", err)
	}
	expectNoMoreQueries(t, mock)
}
