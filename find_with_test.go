package datamapper_test

// Тесты FindWith: загрузка дочерних сущностей одним батчем и раскладка
// по полю родителя. Источник детей — DBLoader (SQL) или заглушка,
// эмулирующая внешний API. Поля-связи помечены db:"-" — эти же тесты
// покрывают их исключение из сканирования и INSERT.
//
// Сущности Order и хелперы orderColumns/orderRow переиспользуются из
// custom_mapper_test.go; у Order поле Items db:"-" — вложенный уровень.

import (
	"context"
	"database/sql/driver"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/dsx90-projects/go-datamapper"
)

// inPlaceholders собирает строку "$1,$2,..." для ожидаемого SQL
func inPlaceholders(n int) string {
	ph := make([]string, n)
	for i := range ph {
		ph[i] = "$" + strconv.Itoa(i+1)
	}
	return strings.Join(ph, ",")
}

// ClientUser — родитель с двумя полями-связями (db:"-"): заказы с
// вложенными позициями и профили
type ClientUser struct {
	datamapper.Entity
	Name     string    `db:"name"`
	Orders   []*Order  `db:"-"`
	Profiles []Profile `db:"-"`
}

// ValClient — родитель со срезом-значением []Order (без указателей)
type ValClient struct {
	datamapper.Entity
	Name   string  `db:"name"`
	Orders []Order `db:"-"`
}

// OrderItem — листья графа: заказ → позиции
type OrderItem struct {
	datamapper.Entity
	OrderID uint   `db:"order_id"`
	SKU     string `db:"sku"`
}

// Profile — вторая связь того же уровня (заказы и профили независимы)
type Profile struct {
	datamapper.Entity
	ClientID uint   `db:"client_id"`
	Bio      string `db:"bio"`
}

// NoIDParent — родитель без поля ID: FindWith должен отказать
type NoIDParent struct {
	Name string
}

var (
	clientColumns  = []string{"id", "created_at", "updated_at", "name"}
	profileColumns = []string{"id", "created_at", "updated_at", "client_id", "bio"}
)

func clientRow(id uint, name string) []driver.Value {
	return []driver.Value{int64(id), testTime, testTime, name}
}

func profileRow(id uint, clientID uint, bio string) []driver.Value {
	return []driver.Value{int64(id), testTime, testTime, int64(clientID), bio}
}

// stubItemsAPI — заглушка внешнего API: реализует ChildLoader[OrderItem]
// без БД; считает вызовы, чтобы проверять «один батч на связь»
type stubItemsAPI struct {
	calls   int
	byOrder map[uint][]OrderItem
}

func (s *stubItemsAPI) LoadByParentIDs(_ context.Context, ids []uint) ([]OrderItem, error) {
	s.calls++
	var out []OrderItem
	for _, id := range ids {
		out = append(out, s.byOrder[id]...)
	}
	return out, nil
}

// failingLoader — источник, всегда возвращающий ошибку (сеть упала и т.п.)
type failingLoader struct{ err error }

func (f failingLoader) LoadByParentIDs(context.Context, []uint) ([]Order, error) {
	return nil, f.err
}

func TestFindWithLoadsOrdersIntoPointerSlice(t *testing.T) {
	store, mock := newTestStore(t)
	clientMapper := datamapper.NewBaseMapper[ClientUser](store, "clients")
	orderMapper := NewOrderMapper(store) // доменный маппер проекта

	// Родители: сущность с полями-связями db:"-" сканируется из своих колонок
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM clients")).
		WillReturnRows(sqlmock.NewRows(clientColumns).
			AddRow(clientRow(1, "Ivan")...).
			AddRow(clientRow(2, "Anna")...))

	// Один батч на связь: user_id IN для всех родителей сразу
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM orders WHERE user_id IN ($1,$2)")).
		WithArgs(1, 2).
		WillReturnRows(sqlmock.NewRows(orderColumns).
			AddRow(orderRow(10, 1, 100.5, "completed")...).
			AddRow(orderRow(11, 1, 200, "pending")...).
			AddRow(orderRow(12, 2, 50, "pending")...))

	users, err := clientMapper.Query().Find(context.Background())
	if err != nil {
		t.Fatalf("Find: %v", err)
	}

	// DBLoader принимает встроенный BaseMapper доменного маппера
	users, err = datamapper.FindWith(context.Background(), users,
		datamapper.DBLoader(orderMapper.BaseMapper, "user_id"),
		func(o Order) uint { return o.UserID }, "Orders")
	if err != nil {
		t.Fatalf("FindWith: %v", err)
	}

	if len(users[0].Orders) != 2 || users[0].Orders[0].ID != 10 || users[0].Orders[1].ID != 11 {
		t.Errorf("заказы первого клиента раскладываются неверно: %+v", users[0].Orders)
	}
	if users[0].Orders[0].Amount != 100.5 {
		t.Errorf("Amount = %f, ожидалось 100.5", users[0].Orders[0].Amount)
	}
	if len(users[1].Orders) != 1 || users[1].Orders[0].ID != 12 {
		t.Errorf("заказы второго клиента раскладываются неверно: %+v", users[1].Orders)
	}
	expectNoMoreQueries(t, mock)
}

func TestFindWithValueSliceAndParentWithoutChildren(t *testing.T) {
	store, mock := newTestStore(t)
	clientMapper := datamapper.NewBaseMapper[ValClient](store, "clients")
	orderMapper := NewOrderMapper(store)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM clients")).
		WillReturnRows(sqlmock.NewRows(clientColumns).
			AddRow(clientRow(1, "Ivan")...).
			AddRow(clientRow(2, "Anna")...).
			AddRow(clientRow(3, "Petr")...))

	// Заказы есть только у первых двух — третий получает nil-срез
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM orders WHERE user_id IN ($1,$2,$3)")).
		WithArgs(1, 2, 3).
		WillReturnRows(sqlmock.NewRows(orderColumns).
			AddRow(orderRow(10, 1, 100, "pending")...).
			AddRow(orderRow(11, 2, 50, "completed")...))

	users, err := clientMapper.Query().Find(context.Background())
	if err != nil {
		t.Fatalf("Find: %v", err)
	}

	users, err = datamapper.FindWith(context.Background(), users,
		datamapper.DBLoader(orderMapper.BaseMapper, "user_id"),
		func(o Order) uint { return o.UserID }, "Orders")
	if err != nil {
		t.Fatalf("FindWith: %v", err)
	}

	if len(users[0].Orders) != 1 || users[0].Orders[0].ID != 10 {
		t.Errorf("срез-значение заполняется неверно: %+v", users[0].Orders)
	}
	if len(users[1].Orders) != 1 || users[1].Orders[0].ID != 11 {
		t.Errorf("срез-значение заполняется неверно: %+v", users[1].Orders)
	}
	if users[2].Orders != nil {
		t.Errorf("родитель без детей должен получить nil-срез, получено %+v", users[2].Orders)
	}
	expectNoMoreQueries(t, mock)
}

func TestFindWithNestedLevelViaAPIStub(t *testing.T) {
	store, mock := newTestStore(t)
	clientMapper := datamapper.NewBaseMapper[ClientUser](store, "clients")
	orderMapper := NewOrderMapper(store)

	// Уровень 1: клиенты (SQL)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM clients")).
		WillReturnRows(sqlmock.NewRows(clientColumns).
			AddRow(clientRow(1, "Ivan")...).
			AddRow(clientRow(2, "Anna")...))
	// Уровень 2: заказы (SQL)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM orders WHERE user_id IN ($1,$2)")).
		WithArgs(1, 2).
		WillReturnRows(sqlmock.NewRows(orderColumns).
			AddRow(orderRow(10, 1, 100, "pending")...).
			AddRow(orderRow(11, 2, 50, "pending")...))
	// Уровень 3: позиции — из «внешнего API», без SQL
	api := &stubItemsAPI{byOrder: map[uint][]OrderItem{
		10: {
			{Entity: datamapper.Entity{ID: 100}, OrderID: 10, SKU: "book"},
			{Entity: datamapper.Entity{ID: 101}, OrderID: 10, SKU: "pen"},
		},
		11: {
			{Entity: datamapper.Entity{ID: 102}, OrderID: 11, SKU: "lamp"},
		},
	}}

	ctx := context.Background()
	users, err := clientMapper.Query().Find(ctx)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	users, err = datamapper.FindWith(ctx, users,
		datamapper.DBLoader(orderMapper.BaseMapper, "user_id"),
		func(o Order) uint { return o.UserID }, "Orders")
	if err != nil {
		t.Fatalf("FindWith (orders): %v", err)
	}

	// Собираем заказы в плоский срез — указатели те же, что в графе
	var orders []*Order
	for i := range users {
		orders = append(orders, users[i].Orders...)
	}
	orders, err = datamapper.FindWith(ctx, orders, api,
		func(i OrderItem) uint { return i.OrderID }, "Items")
	if err != nil {
		t.Fatalf("FindWith (items): %v", err)
	}

	if api.calls != 1 {
		t.Errorf("API должен вызваться одним батчем, вызовов: %d", api.calls)
	}
	if len(users[0].Orders[0].Items) != 2 ||
		users[0].Orders[0].Items[0].ID != 100 ||
		users[0].Orders[0].Items[1].SKU != "pen" {
		t.Errorf("позиции не доехали до вложенного уровня: %+v", users[0].Orders[0].Items)
	}
	if len(users[1].Orders[0].Items) != 1 || users[1].Orders[0].Items[0].SKU != "lamp" {
		t.Errorf("позиции второго клиента потерялись: %+v", users[1].Orders[0].Items)
	}
	// []*Order в поле родителя — те же структуры, что в плоском срезе:
	// вложенная догрузка по указателям видна в исходном графе
	if len(orders) > 0 && orders[0] != users[0].Orders[0] {
		t.Error("плоский срез должен содержать те же указатели, что и поле родителя")
	}
	expectNoMoreQueries(t, mock) // два SQL-запроса, позиции — из заглушки
}

func TestFindWithSiblingRelations(t *testing.T) {
	store, mock := newTestStore(t)
	clientMapper := datamapper.NewBaseMapper[ClientUser](store, "clients")
	orderMapper := NewOrderMapper(store)
	profileMapper := datamapper.NewBaseMapper[Profile](store, "profiles")

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM clients")).
		WillReturnRows(sqlmock.NewRows(clientColumns).AddRow(clientRow(1, "Ivan")...))
	// Две связи — два батч-запроса, независимо друг от друга
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM orders WHERE user_id IN ($1)")).
		WithArgs(1).
		WillReturnRows(sqlmock.NewRows(orderColumns).AddRow(orderRow(10, 1, 100, "pending")...))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM profiles WHERE client_id IN ($1)")).
		WithArgs(1).
		WillReturnRows(sqlmock.NewRows(profileColumns).AddRow(profileRow(30, 1, "go dev")...))

	ctx := context.Background()
	users, err := clientMapper.Query().Find(ctx)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	users, err = datamapper.FindWith(ctx, users,
		datamapper.DBLoader(orderMapper.BaseMapper, "user_id"),
		func(o Order) uint { return o.UserID }, "Orders")
	if err != nil {
		t.Fatalf("FindWith (orders): %v", err)
	}
	users, err = datamapper.FindWith(ctx, users,
		datamapper.DBLoader(profileMapper, "client_id"),
		func(p Profile) uint { return p.ClientID }, "Profiles")
	if err != nil {
		t.Fatalf("FindWith (profiles): %v", err)
	}

	if len(users[0].Orders) != 1 || users[0].Orders[0].ID != 10 {
		t.Errorf("заказы не доехали: %+v", users[0].Orders)
	}
	if len(users[0].Profiles) != 1 || users[0].Profiles[0].Bio != "go dev" {
		t.Errorf("профили не доехали: %+v", users[0].Profiles)
	}
	expectNoMoreQueries(t, mock)
}

func TestFindWithDBTagMinusNotInserted(t *testing.T) {
	store, mock := newTestStore(t)
	clientMapper := datamapper.NewBaseMapper[ClientUser](store, "clients")

	// Поля-связи Orders и Profiles не попадают в INSERT
	mock.ExpectQuery(regexp.QuoteMeta(
		"INSERT INTO clients (created_at,updated_at,name) VALUES ($1,$2,$3) RETURNING id")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "Ivan").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7)))

	client := &ClientUser{Name: "Ivan"}
	if err := clientMapper.Insert(context.Background(), client); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if client.ID != 7 {
		t.Errorf("ID = %d, ожидалось 7", client.ID)
	}
	expectNoMoreQueries(t, mock)
}

// DBLoader режет длинный список id на батчи IN-запросов по 500
// (лимит плейсхолдеров драйверов), результаты склеиваются
func TestDBLoaderChunksLongIDLists(t *testing.T) {
	store, mock := newTestStore(t)
	orderMapper := NewOrderMapper(store)

	const total = 502 // чанк пакета — 500: будет два запроса
	ids := make([]uint, total)
	for i := range ids {
		ids[i] = uint(i + 1)
	}

	first := make([]driver.Value, 500)
	for i := range first {
		first[i] = ids[i]
	}
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM orders WHERE user_id IN (" + inPlaceholders(500) + ")")).
		WithArgs(first...).
		WillReturnRows(sqlmock.NewRows(orderColumns).AddRow(orderRow(10, 1, 100, "pending")...))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM orders WHERE user_id IN ($1,$2)")).
		WithArgs(ids[500], ids[501]).
		WillReturnRows(sqlmock.NewRows(orderColumns).AddRow(orderRow(11, total, 50, "pending")...))

	loader := datamapper.DBLoader(orderMapper.BaseMapper, "user_id")
	children, err := loader.LoadByParentIDs(context.Background(), ids)
	if err != nil {
		t.Fatalf("LoadByParentIDs: %v", err)
	}
	if len(children) != 2 || children[0].ID != 10 || children[1].ID != 11 {
		t.Errorf("дети из обоих батчей должны сойтись в один срез: %+v", children)
	}
	expectNoMoreQueries(t, mock)
}

func TestFindWithEmptyParentsSkipsSource(t *testing.T) {
	api := &stubItemsAPI{byOrder: map[uint][]OrderItem{}}

	users, err := datamapper.FindWith(context.Background(),
		[]ClientUser{}, api, func(i OrderItem) uint { return i.OrderID }, "Orders")
	if err != nil {
		t.Fatalf("FindWith: %v", err)
	}
	if len(users) != 0 {
		t.Errorf("ожидался пустой срез, получено %d", len(users))
	}
	if api.calls != 0 {
		t.Errorf("источник не должен вызываться для пустой выборки, вызовов: %d", api.calls)
	}
}

func TestFindWithErrors(t *testing.T) {
	validParents := []ClientUser{{Name: "Ivan"}}
	validParents[0].ID = 1
	validLoader := failingLoader{}
	validKeyOf := func(o Order) uint { return o.UserID }

	t.Run("нет источника", func(t *testing.T) {
		if _, err := datamapper.FindWith(context.Background(), validParents,
			nil, validKeyOf, "Orders"); err == nil {
			t.Fatal("ожидалась ошибка: источник не задан")
		}
	})
	t.Run("нет keyOf", func(t *testing.T) {
		if _, err := datamapper.FindWith(context.Background(), validParents,
			validLoader, nil, "Orders"); err == nil {
			t.Fatal("ожидалась ошибка: keyOf не задан")
		}
	})
	t.Run("нет поля-приёмника", func(t *testing.T) {
		if _, err := datamapper.FindWith(context.Background(), validParents,
			validLoader, validKeyOf, ""); err == nil {
			t.Fatal("ожидалась ошибка: поле не задано")
		}
	})
	t.Run("несуществующее поле", func(t *testing.T) {
		_, err := datamapper.FindWith(context.Background(), validParents,
			validLoader, validKeyOf, "Missing")
		if err == nil {
			t.Fatal("ожидалась ошибка: поле не найдено")
		}
		if !regexp.MustCompile(`нет поля`).MatchString(err.Error()) {
			t.Errorf("err = %v, ожидалось упоминание \"нет поля\"", err)
		}
	})
	t.Run("поле не срез дочернего типа", func(t *testing.T) {
		_, err := datamapper.FindWith(context.Background(), validParents,
			validLoader, validKeyOf, "Name") // string вместо []Order
		if err == nil {
			t.Fatal("ожидалась ошибка: неверный тип поля")
		}
		if !regexp.MustCompile(`должно быть`).MatchString(err.Error()) {
			t.Errorf("err = %v, ожидалось упоминание \"должно быть\"", err)
		}
	})
	t.Run("у родителя нет ID", func(t *testing.T) {
		parents := []NoIDParent{{Name: "x"}}
		_, err := datamapper.FindWith(context.Background(), parents,
			validLoader, validKeyOf, "Name")
		if err == nil || !regexp.MustCompile(`ID uint`).MatchString(err.Error()) {
			t.Fatalf("err = %v, ожидалась ошибка про поле ID uint", err)
		}
	})
	t.Run("ошибка источника пробрасывается", func(t *testing.T) {
		srcErr := errors.New("api unavailable")
		_, err := datamapper.FindWith(context.Background(), validParents,
			failingLoader{err: srcErr}, validKeyOf, "Orders")
		if !errors.Is(err, srcErr) {
			t.Fatalf("err = %v, ожидался проброс ошибки источника", err)
		}
	})
	t.Run("валидация до запроса к источнику", func(t *testing.T) {
		// Ошибка конфигурации не должна доходить до источника:
		// failingLoader вернул бы свою ошибку, но поле неверное —
		// значит, ошибка именно про поле
		_, err := datamapper.FindWith(context.Background(), validParents,
			failingLoader{}, validKeyOf, "Name")
		if err == nil || regexp.MustCompile(`api`).MatchString(err.Error()) {
			t.Fatalf("err = %v, ожидалась ошибка поля без вызова источника", err)
		}
	})
}
