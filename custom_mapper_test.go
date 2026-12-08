package datamapper_test

// Этот файл демонстрирует контракт универсального пакета: доменные
// сущности (Product, Order) и мапперы с предметными запросами проект
// определяет сам — в самом пакете их нет.

import (
	"context"
	"database/sql/driver"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/dsx90-projects/go-datamapper"
)

// --- сущности проекта ---

type Product struct {
	datamapper.Entity
	Name        string  `db:"name"`
	Description string  `db:"description"`
	Price       float64 `db:"price"`
	Stock       int     `db:"stock"`
}

type Order struct {
	datamapper.Entity
	UserID uint    `db:"user_id"`
	Amount float64 `db:"amount"`
	Status string  `db:"status"`

	// Поле-связь (db:"-"): не колонка — заполняется FindWith и не
	// попадает в сканирование/INSERT (см. find_with_test.go)
	Items []*OrderItem `db:"-"`
}

// --- мапперы проекта: обёртка над BaseMapper + доменные методы ---

type UserMapper struct {
	*datamapper.BaseMapper[User]
}

func NewUserMapper(store *datamapper.Store) *UserMapper {
	return &UserMapper{BaseMapper: datamapper.NewBaseMapper[User](store, "users")}
}

func (m *UserMapper) FindByEmail(ctx context.Context, email string) (*User, error) {
	user, err := m.Query().Where("email = ?", email).One(ctx) // LIMIT 1 подставляется сам
	if err != nil {
		return nil, fmt.Errorf("user with email %s: %w", email, err)
	}
	return user, nil
}

func (m *UserMapper) FindActive(ctx context.Context) ([]User, error) {
	return m.FindWhere(ctx, "is_active = ?", true)
}

func (m *UserMapper) CountActive(ctx context.Context) (int, error) {
	return m.Query().Where("is_active = ?", true).Count(ctx)
}

type ProductMapper struct {
	*datamapper.BaseMapper[Product]
}

func NewProductMapper(store *datamapper.Store) *ProductMapper {
	return &ProductMapper{BaseMapper: datamapper.NewBaseMapper[Product](store, "products")}
}

func (m *ProductMapper) FindInStock(ctx context.Context) ([]Product, error) {
	return m.FindWhere(ctx, "stock > ?", 0)
}

func (m *ProductMapper) FindByPriceRange(ctx context.Context, minPrice, maxPrice float64) ([]Product, error) {
	return m.Query().Where("price BETWEEN ? AND ?", minPrice, maxPrice).OrderBy("price").Find(ctx)
}

// «Сырые» запросы — знание проекта, пишутся на SQL конкретного диалекта
// (здесь Postgres: $1, $2). Инвалидация кэша — на совести метода
func (m *ProductMapper) UpdateStock(ctx context.Context, productID uint, newStock int) error {
	query := "UPDATE products SET stock = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2"
	if _, err := m.Executor(ctx).ExecContext(ctx, query, newStock, productID); err != nil {
		return err
	}
	m.IDMap().Remove("products", productID)
	return nil
}

func (m *ProductMapper) DecreaseStock(ctx context.Context, productID uint, quantity int) error {
	query := "UPDATE products SET stock = stock - $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2 AND stock >= $1"
	result, err := m.Executor(ctx).ExecContext(ctx, query, quantity, productID)
	if err != nil {
		return err
	}
	rowsAffected, _ := result.RowsAffected()
	if rowsAffected == 0 {
		return fmt.Errorf("insufficient stock for product %d", productID)
	}
	m.IDMap().Remove("products", productID)
	return nil
}

func (m *ProductMapper) IncreaseStock(ctx context.Context, productID uint, quantity int) error {
	query := "UPDATE products SET stock = stock + $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2"
	if _, err := m.Executor(ctx).ExecContext(ctx, query, quantity, productID); err != nil {
		return err
	}
	m.IDMap().Remove("products", productID)
	return nil
}

type OrderMapper struct {
	*datamapper.BaseMapper[Order]
}

func NewOrderMapper(store *datamapper.Store) *OrderMapper {
	return &OrderMapper{BaseMapper: datamapper.NewBaseMapper[Order](store, "orders")}
}

func (m *OrderMapper) FindByUserID(ctx context.Context, userID uint) ([]Order, error) {
	return m.Query().Where("user_id = ?", userID).OrderBy("id").Find(ctx)
}

func (m *OrderMapper) FindPending(ctx context.Context) ([]Order, error) {
	return m.FindWhere(ctx, "status = ?", "pending")
}

func (m *OrderMapper) UpdateStatus(ctx context.Context, orderID uint, status string) error {
	query := "UPDATE orders SET status = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2"
	if _, err := m.Executor(ctx).ExecContext(ctx, query, status, orderID); err != nil {
		return err
	}
	m.IDMap().Remove("orders", orderID)
	return nil
}

func (m *OrderMapper) GetTotalAmountByUserID(ctx context.Context, userID uint) (float64, error) {
	var total float64
	query := "SELECT COALESCE(SUM(amount), 0) FROM orders WHERE user_id = $1"
	err := m.Executor(ctx).QueryRowContext(ctx, query, userID).Scan(&total)
	if err != nil {
		return 0, err
	}
	return total, nil
}

// --- тесты доменных мапперов проекта ---

var productColumns = []string{"id", "created_at", "updated_at", "name", "description", "price", "stock"}
var orderColumns = []string{"id", "created_at", "updated_at", "user_id", "amount", "status"}

func orderRow(id uint, userID uint, amount float64, status string) []driver.Value {
	return []driver.Value{int64(id), testTime, testTime, int64(userID), amount, status}
}

func newUserDomainMapper(t *testing.T) (*UserMapper, sqlmock.Sqlmock) {
	t.Helper()
	store, mock := newTestStore(t)
	return NewUserMapper(store), mock
}

func newProductMapper(t *testing.T) (*ProductMapper, *datamapper.IdentityMap, sqlmock.Sqlmock) {
	t.Helper()
	store, mock := newTestStore(t)
	return NewProductMapper(store), store.IDMap(), mock
}

func newOrderMapper(t *testing.T) (*OrderMapper, *datamapper.IdentityMap, sqlmock.Sqlmock) {
	t.Helper()
	store, mock := newTestStore(t)
	return NewOrderMapper(store), store.IDMap(), mock
}

func TestUserMapperFindByEmail(t *testing.T) {
	mapper, mock := newUserDomainMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE email = $1 LIMIT 1")).
		WithArgs("john@example.com").
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(1, "John", "john@example.com", 30, true)...))

	user, err := mapper.FindByEmail(context.Background(), "john@example.com")
	if err != nil {
		t.Fatalf("FindByEmail: %v", err)
	}
	if user.ID != 1 || user.Name != "John" {
		t.Errorf("неверный пользователь: %+v", user)
	}
	expectNoMoreQueries(t, mock)
}

func TestUserMapperFindByEmailNotFound(t *testing.T) {
	mapper, mock := newUserDomainMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE email = $1 LIMIT 1")).
		WithArgs("ghost@example.com").
		WillReturnRows(sqlmock.NewRows(userColumns))

	_, err := mapper.FindByEmail(context.Background(), "ghost@example.com")
	if err == nil {
		t.Fatal("ожидалась ошибка для несуществующего email")
	}
	if want := "user with email ghost@example.com: entity not found"; err.Error() != want {
		t.Errorf("err = %q, ожидалось %q", err.Error(), want)
	}
	expectNoMoreQueries(t, mock)
}

func TestUserMapperFindActive(t *testing.T) {
	mapper, mock := newUserDomainMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE is_active = $1")).
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows(userColumns).
			AddRow(userRow(1, "John", "john@example.com", 30, true)...).
			AddRow(userRow(2, "Alice", "alice@example.com", 25, true)...))

	users, err := mapper.FindActive(context.Background())
	if err != nil {
		t.Fatalf("FindActive: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("len(users) = %d, ожидалось 2", len(users))
	}
	expectNoMoreQueries(t, mock)
}

func TestUserMapperCountActive(t *testing.T) {
	mapper, mock := newUserDomainMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM users WHERE is_active = $1")).
		WithArgs(true).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(3)))

	count, err := mapper.CountActive(context.Background())
	if err != nil {
		t.Fatalf("CountActive: %v", err)
	}
	if count != 3 {
		t.Errorf("CountActive = %d, ожидалось 3", count)
	}
	expectNoMoreQueries(t, mock)
}

func TestProductMapperFindInStock(t *testing.T) {
	mapper, _, mock := newProductMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM products WHERE stock > $1")).
		WithArgs(0).
		WillReturnRows(sqlmock.NewRows(productColumns).AddRow(1, testTime, testTime, "Laptop", "Fast", 999.99, 10))

	products, err := mapper.FindInStock(context.Background())
	if err != nil {
		t.Fatalf("FindInStock: %v", err)
	}
	if len(products) != 1 || products[0].Name != "Laptop" || products[0].Price != 999.99 {
		t.Errorf("неверный результат: %+v", products)
	}
	expectNoMoreQueries(t, mock)
}

func TestProductMapperFindByPriceRange(t *testing.T) {
	mapper, _, mock := newProductMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM products WHERE price BETWEEN $1 AND $2 ORDER BY price ASC")).
		WithArgs(100.0, 1000.0).
		WillReturnRows(sqlmock.NewRows(productColumns).
			AddRow(1, testTime, testTime, "Laptop", "Fast", 999.99, 10).
			AddRow(2, testTime, testTime, "Mouse", "Clicks", 199.99, 50))

	products, err := mapper.FindByPriceRange(context.Background(), 100, 1000)
	if err != nil {
		t.Fatalf("FindByPriceRange: %v", err)
	}
	if len(products) != 2 || products[1].Name != "Mouse" {
		t.Errorf("неверный результат: %+v", products)
	}
	expectNoMoreQueries(t, mock)
}

func TestProductMapperUpdateStockInvalidatesCache(t *testing.T) {
	mapper, idMap, mock := newProductMapper(t)

	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE products SET stock = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2")).
		WithArgs(5, 2).
		WillReturnResult(sqlmock.NewResult(0, 1))

	idMap.Set("products", 2, &Product{Name: "stale"})

	if err := mapper.UpdateStock(context.Background(), 2, 5); err != nil {
		t.Fatalf("UpdateStock: %v", err)
	}
	if _, found := idMap.Get("products", 2); found {
		t.Error("UpdateStock должен инвалидировать кэш продукта")
	}
	expectNoMoreQueries(t, mock)
}

func TestProductMapperDecreaseStock(t *testing.T) {
	mapper, idMap, mock := newProductMapper(t)

	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE products SET stock = stock - $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2 AND stock >= $1")).
		WithArgs(2, 1).
		WillReturnResult(sqlmock.NewResult(0, 1))

	idMap.Set("products", 1, &Product{Name: "Laptop"})

	if err := mapper.DecreaseStock(context.Background(), 1, 2); err != nil {
		t.Fatalf("DecreaseStock: %v", err)
	}
	if _, found := idMap.Get("products", 1); found {
		t.Error("DecreaseStock должен инвалидировать кэш продукта")
	}
	expectNoMoreQueries(t, mock)
}

func TestProductMapperDecreaseStockInsufficient(t *testing.T) {
	mapper, _, mock := newProductMapper(t)

	// stock < quantity: WHERE не совпал ни с одной строкой
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE products SET stock = stock - $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2 AND stock >= $1")).
		WithArgs(999, 1).
		WillReturnResult(sqlmock.NewResult(0, 0))

	err := mapper.DecreaseStock(context.Background(), 1, 999)
	if err == nil {
		t.Fatal("ожидалась ошибка при недостатке товара")
	}
	if !strings.Contains(err.Error(), "insufficient stock") {
		t.Errorf("err = %q, ожидалось упоминание \"insufficient stock\"", err.Error())
	}
	expectNoMoreQueries(t, mock)
}

func TestProductMapperIncreaseStock(t *testing.T) {
	mapper, idMap, mock := newProductMapper(t)

	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE products SET stock = stock + $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2")).
		WithArgs(3, 1).
		WillReturnResult(sqlmock.NewResult(0, 1))

	idMap.Set("products", 1, &Product{Name: "Laptop"})

	if err := mapper.IncreaseStock(context.Background(), 1, 3); err != nil {
		t.Fatalf("IncreaseStock: %v", err)
	}
	if _, found := idMap.Get("products", 1); found {
		t.Error("IncreaseStock должен инвалидировать кэш продукта")
	}
	expectNoMoreQueries(t, mock)
}

func TestOrderMapperFindByUserID(t *testing.T) {
	mapper, _, mock := newOrderMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM orders WHERE user_id = $1 ORDER BY id ASC")).
		WithArgs(5).
		WillReturnRows(sqlmock.NewRows(orderColumns).
			AddRow(orderRow(1, 5, 100.0, "pending")...).
			AddRow(orderRow(2, 5, 50.75, "completed")...))

	orders, err := mapper.FindByUserID(context.Background(), 5)
	if err != nil {
		t.Fatalf("FindByUserID: %v", err)
	}
	if len(orders) != 2 {
		t.Fatalf("len(orders) = %d, ожидалось 2", len(orders))
	}
	if orders[0].UserID != 5 || orders[1].Amount != 50.75 {
		t.Errorf("неверно отсканированы заказы: %+v", orders)
	}
	expectNoMoreQueries(t, mock)
}

func TestOrderMapperFindPending(t *testing.T) {
	mapper, _, mock := newOrderMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM orders WHERE status = $1")).
		WithArgs("pending").
		WillReturnRows(sqlmock.NewRows(orderColumns).AddRow(orderRow(1, 5, 100.0, "pending")...))

	pending, err := mapper.FindPending(context.Background())
	if err != nil {
		t.Fatalf("FindPending: %v", err)
	}
	if len(pending) != 1 || pending[0].Status != "pending" {
		t.Errorf("неверный результат FindPending: %+v", pending)
	}
	expectNoMoreQueries(t, mock)
}

func TestOrderMapperUpdateStatusInvalidatesCache(t *testing.T) {
	mapper, idMap, mock := newOrderMapper(t)

	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE orders SET status = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2")).
		WithArgs("completed", 3).
		WillReturnResult(sqlmock.NewResult(0, 1))

	idMap.Set("orders", 3, &Order{Status: "pending"})

	if err := mapper.UpdateStatus(context.Background(), 3, "completed"); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	if _, found := idMap.Get("orders", 3); found {
		t.Error("UpdateStatus должен инвалидировать кэш заказа")
	}
	expectNoMoreQueries(t, mock)
}

func TestOrderMapperGetTotalAmountByUserID(t *testing.T) {
	mapper, _, mock := newOrderMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT COALESCE(SUM(amount), 0) FROM orders WHERE user_id = $1")).
		WithArgs(5).
		WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(150.75))

	total, err := mapper.GetTotalAmountByUserID(context.Background(), 5)
	if err != nil {
		t.Fatalf("GetTotalAmountByUserID: %v", err)
	}
	if total != 150.75 {
		t.Errorf("total = %v, ожидалось 150.75", total)
	}
	expectNoMoreQueries(t, mock)
}
