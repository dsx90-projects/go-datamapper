package datamapper

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
)

// Mapper — контракт домена, не привязанный к хранилищу: его могут
// реализовать и SQL-мапперы, и мапперы поверх не-SQL баз (Mongo и т.п.)
type Mapper[T any] interface {
	FindByID(ctx context.Context, id uint) (*T, error)
	FindAll(ctx context.Context) ([]T, error)
	Insert(ctx context.Context, entity *T) error
	Update(ctx context.Context, entity *T) error
	Delete(ctx context.Context, id uint) error
	GetTableName() string
}

// BaseMapper — SQL-реализация Mapper[T] поверх Store. Весь SQL
// генерирует билдер squirrel с плейсхолдерами диалекта Store;
// выполнение идёт через Executor, поэтому маппер автоматически
// работает и вне транзакции, и внутри WithinTx.
type BaseMapper[T any] struct {
	store *Store
	table string
}

// NewBaseMapper создает маппер для таблицы table на хранилище store
func NewBaseMapper[T any](store *Store, table string) *BaseMapper[T] {
	return &BaseMapper[T]{store: store, table: table}
}

// Store возвращает хранилище, на котором создан маппер
func (m *BaseMapper[T]) Store() *Store { return m.store }

// IDMap возвращает общий IdentityMap хранилища — чтобы доменные методы
// могли инвалидировать кэш после прямых UPDATE/DELETE
func (m *BaseMapper[T]) IDMap() *IdentityMap { return m.store.IDMap() }

// Executor возвращает исполнитель с учётом транзакции из ctx —
// для предметных запросов доменных мапперов
func (m *BaseMapper[T]) Executor(ctx context.Context) Executor {
	return m.store.Executor(ctx)
}

// GetTableName возвращает имя таблицы
func (m *BaseMapper[T]) GetTableName() string { return m.table }

// --- коннектор к билдеру: каждый конструктор сразу получает диалект ---

func (m *BaseMapper[T]) selectB(cols ...string) sq.SelectBuilder {
	return sq.Select(cols...).From(m.table).
		PlaceholderFormat(m.store.Dialect().PlaceholderFormat())
}

func (m *BaseMapper[T]) insertB() sq.InsertBuilder {
	return sq.Insert(m.table).
		PlaceholderFormat(m.store.Dialect().PlaceholderFormat())
}

func (m *BaseMapper[T]) updateB() sq.UpdateBuilder {
	return sq.Update(m.table).
		PlaceholderFormat(m.store.Dialect().PlaceholderFormat())
}

func (m *BaseMapper[T]) deleteB() sq.DeleteBuilder {
	return sq.Delete(m.table).
		PlaceholderFormat(m.store.Dialect().PlaceholderFormat())
}

// --- CRUD ---

// FindByID находит сущность по ID с использованием Identity Map
func (m *BaseMapper[T]) FindByID(ctx context.Context, id uint) (*T, error) {
	// Проверяем в Identity Map
	if cached, found := m.IDMap().Get(m.table, id); found {
		if entity, ok := cached.(*T); ok {
			return entity, nil
		}
	}

	var entity T
	query, args, err := m.selectB("*").Where(sq.Eq{"id": id}).ToSql()
	if err != nil {
		return nil, err
	}

	rows, err := m.Executor(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("entity not found")
		}
		return nil, err
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("entity not found")
	}
	fields := structColumns(reflect.TypeOf((*T)(nil)).Elem())
	if err := rows.Scan(scanDestinations(reflect.ValueOf(&entity).Elem(), fields, columnNames(rows))...); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Сохраняем в Identity Map
	m.IDMap().Set(m.table, id, &entity)
	return &entity, nil
}

// FindAll находит все сущности
func (m *BaseMapper[T]) FindAll(ctx context.Context) ([]T, error) {
	query, args, err := m.selectB("*").ToSql()
	if err != nil {
		return nil, err
	}
	rows, err := m.Executor(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return m.scanRows(rows)
}

// FindWhere находит сущности по условию. Условие пишется с плейсхолдерами
// ? — диалект сам разложит их по номерам; «сырой» SQL, как и текст
// условия, привязан к диалекту проекта. Для составных запросов
// используйте Query()
func (m *BaseMapper[T]) FindWhere(ctx context.Context, query string, args ...interface{}) ([]T, error) {
	if err := checkPlaceholders(query, args); err != nil {
		return nil, err
	}
	sqlStr, sqlArgs, err := m.selectB("*").Where(sq.Expr(query, args...)).ToSql()
	if err != nil {
		return nil, err
	}
	rows, err := m.Executor(ctx).QueryContext(ctx, sqlStr, sqlArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return m.scanRows(rows)
}

// Insert вставляет новую сущность. Сгенерированный БД id возвращается
// через RETURNING (Postgres) или LastInsertId (MySQL, SQLite) —
// стратегию определяет диалект
func (m *BaseMapper[T]) Insert(ctx context.Context, entity *T) error {
	// Метки времени проставляет пакет: created_at (если нулевая) и updated_at
	touchTimes(reflect.ValueOf(entity).Elem(), true, time.Now())

	fields, values := m.getEntityData(entity)

	// Нулевой ID не вставляем: его сгенерирует БД
	if m.getID(entity) == 0 {
		for i, field := range fields {
			if field == "id" {
				fields = append(fields[:i], fields[i+1:]...)
				values = append(values[:i], values[i+1:]...)
				break
			}
		}
	}

	ib := m.insertB().Columns(fields...).Values(values...)
	if m.store.Dialect().UsesReturningID() {
		ib = ib.Suffix("RETURNING id")
	}
	query, args, err := ib.ToSql()
	if err != nil {
		return err
	}

	var id uint
	if m.store.Dialect().UsesReturningID() {
		if err := m.Executor(ctx).QueryRowContext(ctx, query, args...).Scan(&id); err != nil {
			return err
		}
	} else {
		result, err := m.Executor(ctx).ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		id64, err := result.LastInsertId()
		if err != nil {
			return err
		}
		id = uint(id64)
	}

	// Устанавливаем ID через рефлексию
	m.setID(entity, id)

	// Сохраняем в Identity Map
	m.IDMap().Set(m.table, id, entity)

	return nil
}

// Update обновляет сущность
func (m *BaseMapper[T]) Update(ctx context.Context, entity *T) error {
	id := m.getID(entity)
	if id == 0 {
		return errors.New("cannot update entity without ID")
	}

	// updated_at обновляет пакет
	touchTimes(reflect.ValueOf(entity).Elem(), false, time.Now())

	fields, values := m.getEntityData(entity)
	ub := m.updateB()
	for i, field := range fields {
		if field != "id" {
			ub = ub.Set(field, values[i])
		}
	}
	query, args, err := ub.Where(sq.Eq{"id": id}).ToSql()
	if err != nil {
		return err
	}

	if _, err := m.Executor(ctx).ExecContext(ctx, query, args...); err != nil {
		return err
	}

	// Обновляем в Identity Map
	m.IDMap().Set(m.table, id, entity)

	return nil
}

// Delete удаляет сущность по ID
func (m *BaseMapper[T]) Delete(ctx context.Context, id uint) error {
	query, args, err := m.deleteB().Where(sq.Eq{"id": id}).ToSql()
	if err != nil {
		return err
	}

	if _, err := m.Executor(ctx).ExecContext(ctx, query, args...); err != nil {
		return err
	}

	// Удаляем из Identity Map
	m.IDMap().Remove(m.table, id)

	return nil
}

// Query возвращает билдер составных SELECT-запросов к таблице;
// благодаря встраиванию BaseMapper метод доступен и доменным мапперам
func (m *BaseMapper[T]) Query() *QueryBuilder[T] {
	return NewQuery(m)
}

// --- сканирование и рефлексия ---

// scanRows сканирует строки результата в срез сущностей. Колонки
// сопоставляются полям по именам (db-тег или имя поля в нижнем
// регистре), поэтому порядок колонок в таблице не важен
func (m *BaseMapper[T]) scanRows(rows *sql.Rows) ([]T, error) {
	cols := columnNames(rows)
	fields := structColumns(reflect.TypeOf((*T)(nil)).Elem())

	var entities []T
	for rows.Next() {
		var entity T
		if err := rows.Scan(scanDestinations(reflect.ValueOf(&entity).Elem(), fields, cols)...); err != nil {
			return nil, err
		}
		entities = append(entities, entity)
	}
	return entities, rows.Err()
}

// columnNames возвращает имена колонок результата запроса
func columnNames(rows *sql.Rows) []string {
	cols, err := rows.Columns()
	if err != nil {
		// Columns у открытого результата не падает; ошибка всплывёт
		// при сканировании — возвращаем пустой список
		return nil
	}
	return cols
}

// columnName возвращает имя колонки поля: db-тег или имя поля в нижнем
// регистре. Второе значение — false для неэкспортируемых полей и полей
// с db:"-" (связи, результат FindWith) — они не колонки
func columnName(structField reflect.StructField) (string, bool) {
	if !structField.IsExported() {
		return "", false
	}
	tag := structField.Tag.Get("db")
	if tag == "-" {
		return "", false
	}
	if tag == "" {
		tag = strings.ToLower(structField.Name)
	}
	return tag, true
}

// structColumns сопоставляет имена колонок путям индексов полей типа
// (через встроенные структуры). При совпадении имён колонок побеждает
// первое по порядку объявления поле
func structColumns(t reflect.Type) map[string][]int {
	cols := make(map[string][]int)
	collectColumns(t, nil, cols)
	return cols
}

// collectColumns рекурсивно наполняет карту «колонка → путь поля»
func collectColumns(t reflect.Type, prefix []int, cols map[string][]int) {
	for i := 0; i < t.NumField(); i++ {
		structField := t.Field(i)
		path := append(append([]int{}, prefix...), i)

		if structField.Anonymous && structField.Type.Kind() == reflect.Struct {
			collectColumns(structField.Type, path, cols)
			continue
		}
		name, ok := columnName(structField)
		if !ok {
			continue
		}
		if _, dup := cols[name]; !dup {
			cols[name] = path
		}
	}
}

// scanDestinations собирает приёмники rows.Scan по именам колонок:
// колонка без пары в структуре (например, добавленная в таблицу позже)
// сканируется в throwaway-переменную и отбрасывается, не ломая
// сканирование; поля структуры без колонки в результате остаются
// нулевыми
func scanDestinations(v reflect.Value, fields map[string][]int, cols []string) []interface{} {
	dest := make([]interface{}, len(cols))
	for i, name := range cols {
		if path, ok := fields[name]; ok {
			dest[i] = v.FieldByIndex(path).Addr().Interface()
		} else {
			dest[i] = new(interface{})
		}
	}
	return dest
}

// getEntityData возвращает данные сущности в виде полей и значений
func (m *BaseMapper[T]) getEntityData(entity *T) ([]string, []interface{}) {
	v := reflect.ValueOf(entity).Elem()

	fields := make([]string, 0, v.NumField())
	values := make([]interface{}, 0, v.NumField())
	collectEntityData(v, &fields, &values)

	return fields, values
}

// collectEntityData рекурсивно собирает db-колонки и значения,
// разворачивая встроенные (анонимные) структуры
func collectEntityData(v reflect.Value, fields *[]string, values *[]interface{}) {
	t := v.Type()

	for i := 0; i < t.NumField(); i++ {
		structField := t.Field(i)
		field := v.Field(i)

		if structField.Anonymous && field.Kind() == reflect.Struct {
			collectEntityData(field, fields, values)
			continue
		}
		col, ok := columnName(structField)
		if !ok {
			continue
		}
		*fields = append(*fields, col)
		*values = append(*values, field.Interface())
	}
}

// idField находит поле сущности, отображаемое на колонку id, рекурсивно
// во встроенных структурах; поле должно быть uint
func idField(v reflect.Value) (reflect.Value, bool) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		structField := t.Field(i)
		field := v.Field(i)

		if structField.Anonymous && field.Kind() == reflect.Struct {
			if inner, ok := idField(field); ok {
				return inner, true
			}
			continue
		}
		col, ok := columnName(structField)
		if !ok || col != "id" {
			continue
		}
		if field.Kind() == reflect.Uint {
			return field, true
		}
	}
	return reflect.Value{}, false
}

// getID получает ID сущности через рефлексию: поле, отображаемое на
// колонку id (db-тег "id" или поле ID)
func (m *BaseMapper[T]) getID(entity *T) uint {
	f, ok := idField(reflect.ValueOf(entity).Elem())
	if !ok {
		return 0
	}
	return uint(f.Uint())
}

// setID устанавливает ID сущности через рефлексию
func (m *BaseMapper[T]) setID(entity *T, id uint) {
	if f, ok := idField(reflect.ValueOf(entity).Elem()); ok && f.CanSet() {
		f.SetUint(uint64(id))
	}
}

var timeType = reflect.TypeOf(time.Time{})

// touchTimes проставляет метки времени: при вставке — CreatedAt (если
// осталась нулевой) и UpdatedAt, при обновлении — только UpdatedAt.
// Поля ищутся рекурсивно во встроенных структурах; если их нет,
// сущность не трогается — метки может выставлять и сам проект
func touchTimes(v reflect.Value, withCreated bool, now time.Time) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		structField := t.Field(i)
		field := v.Field(i)

		if structField.Anonymous && field.Kind() == reflect.Struct {
			touchTimes(field, withCreated, now)
			continue
		}
		if !field.CanSet() || field.Type() != timeType {
			continue
		}
		switch structField.Name {
		case "UpdatedAt":
			field.Set(reflect.ValueOf(now))
		case "CreatedAt":
			if withCreated && field.IsZero() {
				field.Set(reflect.ValueOf(now))
			}
		}
	}
}
