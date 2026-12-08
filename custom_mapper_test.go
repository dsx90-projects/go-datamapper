package datamapper_test

// Этот файл демонстрирует контракт универсального пакета: доменные
// сущности (Product, Order) и мапперы с предметными запросами проект
// определяет сам — в самом пакете их нет.

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"test/datamapper"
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
}

// --- мапперы проекта: обёртка над BaseMapper + доменные методы ---

type UserMapper struct {
	*datamapper.BaseMapper[User]
}

func NewUserMapper(db *sql.DB, idMap *datamapper.IdentityMap) *UserMapper {
	return &UserMapper{BaseMapper: datamapper.NewBaseMapper[User](db, "users", idMap)}
}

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

func (m *UserMapper) FindActive() ([]User, error) {
	return m.FindWhere("is_active = $1", true)
}

func (m *UserMapper) CountActive() (int, error) {
	var count int
	query := "SELECT COUNT(*) FROM users WHERE is_active = $1"
	err := m.DB().QueryRow(query, true).Scan(&count)
	if err != nil {
		return 0, err
	}
	return count, nil
}

type ProductMapper struct {
	*datamapper.BaseMapper[Product]
}

func NewProductMapper(db *sql.DB, idMap *datamapper.IdentityMap) *ProductMapper {
	return &ProductMapper{BaseMapper: datamapper.NewBaseMapper[Product](db, "products", idMap)}
}

func (m *ProductMapper) FindInStock() ([]Product, error) {
	return m.FindWhere("stock > $1", 0)
}

func (m *ProductMapper) FindByPriceRange(minPrice, maxPrice float64) ([]Product, error) {
	return m.FindWhere("price BETWEEN $1 AND $2", minPrice, maxPrice)
}

func (m *ProductMapper) UpdateStock(productID uint, newStock int) error {
	query := "UPDATE products SET stock = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2"
	if _, err := m.DB().Exec(query, newStock, productID); err != nil {
		return err
	}
	m.IDMap().Remove("products", productID)
	return nil
}

func (m *ProductMapper) DecreaseStock(productID uint, quantity int) error {
	query := "UPDATE products SET stock = stock - $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2 AND stock >= $1"
	result, err := m.DB().Exec(query, quantity, productID)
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

func (m *ProductMapper) IncreaseStock(productID uint, quantity int) error {
	query := "UPDATE products SET stock = stock + $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2"
	if _, err := m.DB().Exec(query, quantity, productID); err != nil {
		return err
	}
	m.IDMap().Remove("products", productID)
	return nil
}

type OrderMapper struct {
	*datamapper.BaseMapper[Order]
}

func NewOrderMapper(db *sql.DB, idMap *datamapper.IdentityMap) *OrderMapper {
	return &OrderMapper{BaseMapper: datamapper.NewBaseMapper[Order](db, "orders", idMap)}
}

func (m *OrderMapper) FindByUserID(userID uint) ([]Order, error) {
	return m.FindWhere("user_id = $1", userID)
}

func (m *OrderMapper) FindPending() ([]Order, error) {
	return m.FindWhere("status = $1", "pending")
}

func (m *OrderMapper) UpdateStatus(orderID uint, status string) error {
	query := "UPDATE orders SET status = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2"
	if _, err := m.DB().Exec(query, status, orderID); err != nil {
		return err
	}
	m.IDMap().Remove("orders", orderID)
	return nil
}

func (m *OrderMapper) GetTotalAmountByUserID(userID uint) (float64, error) {
	var total float64
	query := "SELECT COALESCE(SUM(amount), 0) FROM orders WHERE user_id = $1"
	err := m.DB().QueryRow(query, userID).Scan(&total)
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
	db, mock := newTestDB(t)
	return NewUserMapper(db, datamapper.NewIdentityMap()), mock
}

func newProductMapper(t *testing.T) (*ProductMapper, *datamapper.IdentityMap, sqlmock.Sqlmock) {
	t.Helper()
	db, mock := newTestDB(t)
	idMap := datamapper.NewIdentityMap()
	return NewProductMapper(db, idMap), idMap, mock
}

func newOrderMapper(t *testing.T) (*OrderMapper, *datamapper.IdentityMap, sqlmock.Sqlmock) {
	t.Helper()
	db, mock := newTestDB(t)
	idMap := datamapper.NewIdentityMap()
	return NewOrderMapper(db, idMap), idMap, mock
}

func TestUserMapperFindByEmail(t *testing.T) {
	mapper, mock := newUserDomainMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE email = $1")).
		WithArgs("john@example.com").
		WillReturnRows(sqlmock.NewRows(userColumns).AddRow(userRow(1, "John", "john@example.com", 30, true)...))

	user, err := mapper.FindByEmail("john@example.com")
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

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM users WHERE email = $1")).
		WithArgs("ghost@example.com").
		WillReturnRows(sqlmock.NewRows(userColumns))

	_, err := mapper.FindByEmail("ghost@example.com")
	if err == nil {
		t.Fatal("ожидалась ошибка для несуществующего email")
	}
	if want := "user with email ghost@example.com not found"; err.Error() != want {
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

	users, err := mapper.FindActive()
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

	count, err := mapper.CountActive()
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

	products, err := mapper.FindInStock()
	if err != nil {
		t.Fatalf("FindInStock: %v", err)
	}
	if len(products) != 1 || products[0].Name != "Laptop" || products[0].Price != 999.99 {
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

	if err := mapper.UpdateStock(2, 5); err != nil {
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

	if err := mapper.DecreaseStock(1, 2); err != nil {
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

	err := mapper.DecreaseStock(1, 999)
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

	if err := mapper.IncreaseStock(1, 3); err != nil {
		t.Fatalf("IncreaseStock: %v", err)
	}
	if _, found := idMap.Get("products", 1); found {
		t.Error("IncreaseStock должен инвалидировать кэш продукта")
	}
	expectNoMoreQueries(t, mock)
}

func TestOrderMapperFindByUserID(t *testing.T) {
	mapper, _, mock := newOrderMapper(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM orders WHERE user_id = $1")).
		WithArgs(5).
		WillReturnRows(sqlmock.NewRows(orderColumns).
			AddRow(orderRow(1, 5, 100.0, "pending")...).
			AddRow(orderRow(2, 5, 50.75, "completed")...))

	orders, err := mapper.FindByUserID(5)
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

	pending, err := mapper.FindPending()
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

	if err := mapper.UpdateStatus(3, "completed"); err != nil {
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

	total, err := mapper.GetTotalAmountByUserID(5)
	if err != nil {
		t.Fatalf("GetTotalAmountByUserID: %v", err)
	}
	if total != 150.75 {
		t.Errorf("total = %v, ожидалось 150.75", total)
	}
	expectNoMoreQueries(t, mock)
}
