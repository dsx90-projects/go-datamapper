package datamapper

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// Mapper интерфейс для DataMapper паттерна
type Mapper[T any] interface {
	FindByID(id uint) (*T, error)
	FindAll() ([]T, error)
	FindWhere(query string, args ...interface{}) ([]T, error)
	Insert(entity *T) error
	Update(entity *T) error
	Delete(id uint) error
	GetTableName() string
}

// BaseMapper базовая реализация маппера
type BaseMapper[T any] struct {
	db     *sql.DB
	table  string
	idMap  *IdentityMap
}

// NewBaseMapper создает новый базовый маппер
func NewBaseMapper[T any](db *sql.DB, table string, idMap *IdentityMap) *BaseMapper[T] {
	return &BaseMapper[T]{
		db:    db,
		table: table,
		idMap: idMap,
	}
}

// FindByID находит сущность по ID с использованием Identity Map
func (m *BaseMapper[T]) FindByID(id uint) (*T, error) {
	// Проверяем в Identity Map
	if cached, found := m.idMap.Get(m.table, id); found {
		if entity, ok := cached.(*T); ok {
			return entity, nil
		}
	}

	var entity T
	query := fmt.Sprintf("SELECT * FROM %s WHERE id = $1", m.table)
	err := m.db.QueryRow(query, id).Scan(m.getFields(&entity)...)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("entity not found")
		}
		return nil, err
	}

	// Сохраняем в Identity Map
	m.idMap.Set(m.table, id, &entity)
	return &entity, nil
}

// FindAll находит все сущности
func (m *BaseMapper[T]) FindAll() ([]T, error) {
	query := fmt.Sprintf("SELECT * FROM %s", m.table)
	rows, err := m.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entities []T
	for rows.Next() {
		var entity T
		err := rows.Scan(m.getFields(&entity)...)
		if err != nil {
			return nil, err
		}
		entities = append(entities, entity)
	}

	return entities, nil
}

// FindWhere находит сущности по условию
func (m *BaseMapper[T]) FindWhere(query string, args ...interface{}) ([]T, error) {
	fullQuery := fmt.Sprintf("SELECT * FROM %s WHERE %s", m.table, query)
	rows, err := m.db.Query(fullQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entities []T
	for rows.Next() {
		var entity T
		err := rows.Scan(m.getFields(&entity)...)
		if err != nil {
			return nil, err
		}
		entities = append(entities, entity)
	}

	return entities, nil
}

// Insert вставляет новую сущность
func (m *BaseMapper[T]) Insert(entity *T) error {
	fields, values := m.getEntityData(entity)

	// Нулевой ID не вставляем: его сгенерирует БД (RETURNING id)
	if m.getID(entity) == 0 {
		for i, field := range fields {
			if field == "id" {
				fields = append(fields[:i], fields[i+1:]...)
				values = append(values[:i], values[i+1:]...)
				break
			}
		}
	}

	placeholders := make([]string, len(values))
	for i := range placeholders {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}

	query := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s) RETURNING id",
		m.table,
		strings.Join(fields, ", "),
		strings.Join(placeholders, ", "),
	)

	var id uint
	err := m.db.QueryRow(query, values...).Scan(&id)
	if err != nil {
		return err
	}

	// Устанавливаем ID через рефлексию
	m.setID(entity, id)
	
	// Сохраняем в Identity Map
	m.idMap.Set(m.table, id, entity)
	
	return nil
}

// Update обновляет сущность
func (m *BaseMapper[T]) Update(entity *T) error {
	id := m.getID(entity)
	if id == 0 {
		return errors.New("cannot update entity without ID")
	}

	fields, values := m.getEntityData(entity)
	setClauses := make([]string, 0, len(fields))
	for _, field := range fields {
		if field != "id" {
			setClauses = append(setClauses, fmt.Sprintf("%s = $%d", field, len(setClauses)+1))
		}
	}

	// Фильтруем значения, исключая ID
	updateValues := make([]interface{}, 0, len(values)-1)
	for i, field := range fields {
		if field != "id" {
			updateValues = append(updateValues, values[i])
		}
	}
	updateValues = append(updateValues, id)

	query := fmt.Sprintf(
		"UPDATE %s SET %s WHERE id = $%d",
		m.table,
		strings.Join(setClauses, ", "),
		len(updateValues),
	)

	_, err := m.db.Exec(query, updateValues...)
	if err != nil {
		return err
	}

	// Обновляем в Identity Map
	m.idMap.Set(m.table, id, entity)
	
	return nil
}

// Delete удаляет сущность по ID
func (m *BaseMapper[T]) Delete(id uint) error {
	query := fmt.Sprintf("DELETE FROM %s WHERE id = $1", m.table)
	_, err := m.db.Exec(query, id)
	if err != nil {
		return err
	}

	// Удаляем из Identity Map
	m.idMap.Remove(m.table, id)
	
	return nil
}

// GetTableName возвращает имя таблицы
func (m *BaseMapper[T]) GetTableName() string {
	return m.table
}

// DB возвращает подключение к базе данных — для предметных запросов,
// которые не покрывает BaseMapper (агрегаты, UPDATE со спецификой и т.д.)
func (m *BaseMapper[T]) DB() *sql.DB {
	return m.db
}

// IDMap возвращает IdentityMap маппера — чтобы доменные методы
// могли инвалидировать кэш после прямых UPDATE/DELETE
func (m *BaseMapper[T]) IDMap() *IdentityMap {
	return m.idMap
}

// getFields возвращает поля сущности для сканирования
func (m *BaseMapper[T]) getFields(entity *T) []interface{} {
	v := reflect.ValueOf(entity).Elem()
	return scanTargets(v)
}

// scanTargets рекурсивно собирает указатели на поля, разворачивая
// встроенные (анонимные) структуры вроде Entity
func scanTargets(v reflect.Value) []interface{} {
	t := v.Type()
	fields := make([]interface{}, 0, t.NumField())

	for i := 0; i < t.NumField(); i++ {
		structField := t.Field(i)
		field := v.Field(i)

		if structField.Anonymous && field.Kind() == reflect.Struct {
			fields = append(fields, scanTargets(field)...)
			continue
		}
		if !structField.IsExported() {
			continue
		}
		fields = append(fields, field.Addr().Interface())
	}

	return fields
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
		if !structField.IsExported() {
			continue
		}

		dbTag := structField.Tag.Get("db")
		if dbTag != "" {
			*fields = append(*fields, dbTag)
		} else {
			*fields = append(*fields, strings.ToLower(structField.Name))
		}
		*values = append(*values, field.Interface())
	}
}

// getID получает ID сущности через рефлексию
func (m *BaseMapper[T]) getID(entity *T) uint {
	v := reflect.ValueOf(entity).Elem()
	idField := v.FieldByName("ID")
	if idField.IsValid() && idField.Kind() == reflect.Uint {
		return uint(idField.Uint())
	}
	return 0
}

// setID устанавливает ID сущности через рефлексию
func (m *BaseMapper[T]) setID(entity *T, id uint) {
	v := reflect.ValueOf(entity).Elem()
	idField := v.FieldByName("ID")
	if idField.IsValid() && idField.CanSet() && idField.Kind() == reflect.Uint {
		idField.SetUint(uint64(id))
	}
}
