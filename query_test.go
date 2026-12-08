package datamapper_test

// Тесты QueryBuilder: сборка составных SELECT-запросов поверх BaseMapper.
// Условия пишутся с ?, диалект Store (Postgres) раскладывает их в $1, $2...

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/dsx90-projects/go-datamapper"
)

func TestQueryBuilderChainedFind(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM users WHERE age > $1 AND is_active = $2 ORDER BY created_at DESC, id ASC LIMIT 10")).
		WithArgs(18, true).
		WillReturnRows(sqlmock.NewRows(userColumns).
			AddRow(userRow(1, "John", "john@example.com", 30, true)...).
			AddRow(userRow(2, "Alice", "alice@example.com", 25, true)...))

	users, err := mapper.Query().
		Where("age > ?", 18).
		AndWhere("is_active = ?", true).
		OrderBy("created_at", "DESC").
		OrderBy("id").
		Limit(10).
		Find(context.Background())
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("len(users) = %d, ожидалось 2", len(users))
	}
	if users[0].ID != 1 || users[0].Name != "John" || users[0].Age != 30 || !users[1].IsActive {
		t.Errorf("неверно отсканированы строки: %+v", users)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderWhereJoinsWithAnd(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	// Повторный Where эквивалентен AndWhere
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE age > $1 AND age < $2")).
		WithArgs(18, 65).
		WillReturnRows(sqlmock.NewRows(userColumns))

	if _, err := mapper.Query().Where("age > ?", 18).Where("age < ?", 65).Find(context.Background()); err != nil {
		t.Fatalf("Find: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderOrWhere(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE age > $1 OR is_active = $2")).
		WithArgs(40, false).
		WillReturnRows(sqlmock.NewRows(userColumns))

	if _, err := mapper.Query().Where("age > ?", 40).OrWhere("is_active = ?", false).Find(context.Background()); err != nil {
		t.Fatalf("Find: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderPlaceholderOrder(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	// Плейсхолдеры каждого условия локальны — ? идут по порядку добавления
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM users WHERE age BETWEEN $1 AND $2 AND name = $3 OR email = $4")).
		WithArgs(18, 65, "John", "john@example.com").
		WillReturnRows(sqlmock.NewRows(userColumns))

	if _, err := mapper.Query().
		Where("age BETWEEN ? AND ?", 18, 65).
		AndWhere("name = ?", "John").
		OrWhere("email = ?", "john@example.com").
		Find(context.Background()); err != nil {
		t.Fatalf("Find: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderLimitOffset(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users ORDER BY id ASC LIMIT 10 OFFSET 20")).
		WillReturnRows(sqlmock.NewRows(userColumns))

	if _, err := mapper.Query().OrderBy("id").Limit(10).Offset(20).Find(context.Background()); err != nil {
		t.Fatalf("Find: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderOffsetWithoutLimit(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users OFFSET 30")).
		WillReturnRows(sqlmock.NewRows(userColumns))

	if _, err := mapper.Query().Offset(30).Find(context.Background()); err != nil {
		t.Fatalf("Find: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderFindWithoutConditions(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	// Пустой билдер — эквивалент FindAll
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users")).
		WillReturnRows(sqlmock.NewRows(userColumns))

	users, err := mapper.Query().Find(context.Background())
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if users != nil && len(users) != 0 {
		t.Errorf("ожидался пустой срез, получено %d элементов", len(users))
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderOne(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE email = $1 LIMIT 1")).
		WithArgs("john@example.com").
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(3, "John", "john@example.com", 30, true)...))

	user, err := mapper.Query().Where("email = ?", "john@example.com").Limit(1).One(context.Background())
	if err != nil {
		t.Fatalf("One: %v", err)
	}
	if user.ID != 3 || user.Name != "John" || user.Email != "john@example.com" {
		t.Errorf("неверная сущность: %+v", user)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderOneForcesLimitOne(t *testing.T) {
	cases := []struct {
		name  string
		build func(q *datamapper.QueryBuilder[User]) *datamapper.QueryBuilder[User]
	}{
		{"без Limit", func(q *datamapper.QueryBuilder[User]) *datamapper.QueryBuilder[User] {
			return q.Where("email = ?", "john@example.com")
		}},
		{"с большим Limit — один всё равно LIMIT 1", func(q *datamapper.QueryBuilder[User]) *datamapper.QueryBuilder[User] {
			return q.Where("email = ?", "john@example.com").Limit(10)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapper, _, mock := newUserMapper(t)

			mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE email = $1 LIMIT 1")).
				WithArgs("john@example.com").
				WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(3, "John", "john@example.com", 30, true)...))

			user, err := tc.build(mapper.Query()).One(context.Background())
			if err != nil {
				t.Fatalf("One: %v", err)
			}
			if user.ID != 3 || user.Name != "John" {
				t.Errorf("неверная сущность: %+v", user)
			}
			expectNoMoreQueries(t, mock)
		})
	}
}

func TestQueryBuilderOneNotFound(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE email = $1 LIMIT 1")).
		WithArgs("ghost@example.com").
		WillReturnRows(sqlmock.NewRows(userColumns))

	_, err := mapper.Query().Where("email = ?", "ghost@example.com").Limit(1).One(context.Background())
	if err == nil || err.Error() != "entity not found" {
		t.Errorf("err = %v, ожидалось \"entity not found\"", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderCountIgnoresPaging(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	// Count учитывает только WHERE — ORDER BY/LIMIT/OFFSET в SQL не попадают
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM users WHERE is_active = $1")).
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(7)))

	count, err := mapper.Query().
		Where("is_active = ?", true).
		OrderBy("created_at", "DESC").
		Limit(10).
		Offset(20).
		Count(context.Background())
	if err != nil {
		t.Fatalf("Count: %v", err)
	}
	if count != 7 {
		t.Errorf("Count = %d, ожидалось 7", count)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderSQLWithoutExecution(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	query, args, err := mapper.Query().
		Where("age > ?", 18).
		OrderBy("id", "desc").
		Limit(5).
		SQL()
	if err != nil {
		t.Fatalf("SQL: %v", err)
	}
	if want := "SELECT * FROM users WHERE age > $1 ORDER BY id DESC LIMIT 5"; query != want {
		t.Errorf("SQL = %q, ожидалось %q", query, want)
	}
	if len(args) != 1 || args[0] != 18 {
		t.Errorf("args = %v, ожидалось [18]", args)
	}
	expectNoMoreQueries(t, mock) // ни один запрос не должен был выполниться
}

func TestQueryBuilderBuildErrors(t *testing.T) {
	cases := []struct {
		name       string
		build      func(q *datamapper.QueryBuilder[User])
		wantSubstr string // пусто — проверяем только наличие ошибки
	}{
		{"пустое условие", func(q *datamapper.QueryBuilder[User]) { q.Where("", 1) }, "where"},
		{"orWhere первым условием", func(q *datamapper.QueryBuilder[User]) { q.OrWhere("age > ?", 18) }, "orWhere"},
		{"плохое направление", func(q *datamapper.QueryBuilder[User]) { q.OrderBy("id", "sideways") }, "orderby"},
		{"пустая колонка", func(q *datamapper.QueryBuilder[User]) { q.OrderBy("") }, "orderby"},
		{"отрицательный limit", func(q *datamapper.QueryBuilder[User]) { q.Limit(-1) }, "limit"},
		{"отрицательный offset", func(q *datamapper.QueryBuilder[User]) { q.Offset(-3) }, "offset"},
		// Несоответствие ? и аргументов проверяет валидация пакета
		{"лишний аргумент", func(q *datamapper.QueryBuilder[User]) { q.Where("age > ?", 18, 65) }, "плейсхолдер"},
		{"нехватка аргументов", func(q *datamapper.QueryBuilder[User]) { q.Where("age > ? AND age < ?", 18) }, "плейсхолдер"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapper, _, _ := newUserMapper(t)
			q := mapper.Query()
			tc.build(q)
			_, _, err := q.SQL()
			if err == nil {
				t.Fatal("ожидалась ошибка сборки")
			}
			if tc.wantSubstr != "" && !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Errorf("err = %v, ожидалось упоминание %q", err, tc.wantSubstr)
			}
		})
	}
}

func TestQueryBuilderFindReturnsBuildError(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	if _, err := mapper.Query().Limit(-1).Find(context.Background()); err == nil {
		t.Fatal("Find должен вернуть ошибку билдера без выполнения запроса")
	}
	expectNoMoreQueries(t, mock) // SQL выполняться не должен
}

func TestQueryBuilderDBErrorPropagates(t *testing.T) {
	mapper, _, mock := newUserMapper(t)

	dbErr := errors.New("connection refused")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE is_active = $1")).
		WillReturnError(dbErr)

	if _, err := mapper.Query().Where("is_active = ?", true).Find(context.Background()); !errors.Is(err, dbErr) {
		t.Errorf("ошибка БД должна пробрасываться, получено: %v", err)
	}
	expectNoMoreQueries(t, mock)
}

func TestQueryBuilderOnDomainMapper(t *testing.T) {
	// Query() продвигается на доменные мапперы, встраивающие BaseMapper
	store, mock := newTestStore(t)
	userMapper := NewUserMapper(store)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM users WHERE email = $1 AND age > $2 ORDER BY id ASC LIMIT 5")).
		WithArgs("john@example.com", 18).
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(1, "John", "john@example.com", 30, true)...))

	users, err := userMapper.Query().
		Where("email = ?", "john@example.com").
		AndWhere("age > ?", 18).
		OrderBy("id").
		Limit(5).
		Find(context.Background())
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if len(users) != 1 || users[0].Email != "john@example.com" {
		t.Errorf("неверный результат: %+v", users)
	}
	expectNoMoreQueries(t, mock)
}
