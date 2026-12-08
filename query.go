package datamapper

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sq "github.com/Masterminds/squirrel"
)

// condition — одно условие WHERE; плейсхолдеры ? локальны для условия
type condition struct {
	expr string
	args []interface{}
	or   bool // соединяется с предыдущим через OR (иначе через AND)
}

// QueryBuilder — коннектор между пакетом и универсальным SQL-билдером
// squirrel. Условия, сортировки и пейджинг копятся здесь, итоговый SQL
// собирает squirrel с плейсхолдерами диалекта хранилища ($1, $2... у
// Postgres, ? у MySQL и SQLite):
//
//	users, err := mapper.Query().
//	    Where("age > ?", 18).
//	    AndWhere("is_active = ?", true).
//	    OrderBy("created_at", "DESC").
//	    Limit(10).
//	    Find(ctx)
//
// Плейсхолдеры в каждом условии нумеруются с единицы локально и могут
// повторяться от условия к условию — squirrel раскладывает их в сквозную
// нумерацию по порядку добавления условий. Внутри строковых литералов
// условия экранируйте вопросительный знак двойным: ?? — он станет
// литеральным ? в итоговом SQL.
//
// Условия соединяются слева направо коннектором очередного условия
// (Where/AndWhere — AND, OrWhere — OR); действует стандартный приоритет
// SQL: AND связывает сильнее OR. Для группировки пишите условие целиком:
// Where("(a = ? OR b = ?)", x, y).
//
// В SQL подставляются только значения плейсхолдеров; текст условий и имена
// колонок попадают в запрос как есть — они должны приходить из кода
// проекта, а не от пользователя.
//
// Списковые выборки в IdentityMap не попадают — как и FindAll/FindWhere.
type QueryBuilder[T any] struct {
	mapper    *BaseMapper[T]
	conds     []condition
	orderBys  []string
	limit     uint64
	offset    uint64
	hasLimit  bool
	hasOffset bool
	err       error
}

// NewQuery начинает построение запроса к таблице маппера.
// Тот же билдер доступен через метод BaseMapper.Query
func NewQuery[T any](m *BaseMapper[T]) *QueryBuilder[T] {
	return &QueryBuilder[T]{mapper: m}
}

// Where добавляет условие: первое начинает WHERE, повторные вызовы
// соединяются через AND (как AndWhere)
func (q *QueryBuilder[T]) Where(cond string, args ...interface{}) *QueryBuilder[T] {
	return q.addCond(cond, args, false)
}

// AndWhere добавляет условие, соединённое через AND с предыдущими
func (q *QueryBuilder[T]) AndWhere(cond string, args ...interface{}) *QueryBuilder[T] {
	return q.addCond(cond, args, false)
}

// OrWhere добавляет условие, соединённое через OR с предыдущими.
// Первым условием билдера быть не может: соединять через OR нечего —
// вызов откладывает ошибку, которую вернут Find/One/Count/SQL
func (q *QueryBuilder[T]) OrWhere(cond string, args ...interface{}) *QueryBuilder[T] {
	return q.addCond(cond, args, true)
}

// countPlaceholders считает плейсхолдеры ? в условии; двойной ??
// считается экранированным знаком вопроса (squirrel превращает его
// в литеральный ? при подстановке диалекта)
func countPlaceholders(expr string) int {
	n := 0
	for i := 0; i < len(expr); i++ {
		if expr[i] != '?' {
			continue
		}
		if i+1 < len(expr) && expr[i+1] == '?' {
			i++ // ?? — экранированный ?
			continue
		}
		n++
	}
	return n
}

// checkPlaceholders проверяет, что число ? в условии равно числу
// аргументов — сам squirrel с обычными аргументами это не проверяет
func checkPlaceholders(cond string, args []interface{}) error {
	if n := countPlaceholders(cond); n != len(args) {
		return fmt.Errorf("условие %q: %d плейсхолдер(ов), передано %d аргумент(ов)", cond, n, len(args))
	}
	return nil
}

// addCond добавляет условие; ошибки валидации откладываются до сборки
func (q *QueryBuilder[T]) addCond(cond string, args []interface{}, or bool) *QueryBuilder[T] {
	if cond == "" {
		return q.setErr(errors.New("where: пустое условие"))
	}
	if or && len(q.conds) == 0 {
		return q.setErr(errors.New("orWhere: условие не может быть первым — нечего соединять через OR, начните с Where/AndWhere"))
	}
	if err := checkPlaceholders(cond, args); err != nil {
		return q.setErr(err)
	}
	q.conds = append(q.conds, condition{expr: cond, args: args, or: or})
	return q
}

// OrderBy добавляет колонку в ORDER BY. Направление "ASC"/"DESC"
// (регистр не важен), по умолчанию ASC. Повторные вызовы дополняют
// сортировку
func (q *QueryBuilder[T]) OrderBy(column string, dir ...string) *QueryBuilder[T] {
	if column == "" {
		return q.setErr(errors.New("orderby: пустое имя колонки"))
	}
	direction := "ASC"
	if len(dir) > 0 {
		direction = strings.ToUpper(strings.TrimSpace(dir[0]))
		if direction != "ASC" && direction != "DESC" {
			return q.setErr(fmt.Errorf("orderby: недопустимое направление %q (ASC или DESC)", dir[0]))
		}
	}
	q.orderBys = append(q.orderBys, column+" "+direction)
	return q
}

// Limit ограничивает число возвращаемых строк
func (q *QueryBuilder[T]) Limit(n int) *QueryBuilder[T] {
	if n < 0 {
		return q.setErr(fmt.Errorf("limit: отрицательное значение %d", n))
	}
	q.limit, q.hasLimit = uint64(n), true
	return q
}

// Offset пропускает n строк — пагинация вместе с Limit
func (q *QueryBuilder[T]) Offset(n int) *QueryBuilder[T] {
	if n < 0 {
		return q.setErr(fmt.Errorf("offset: отрицательное значение %d", n))
	}
	q.offset, q.hasOffset = uint64(n), true
	return q
}

// setErr запоминает первую ошибку билдера — её вернут Find/One/Count/SQL
func (q *QueryBuilder[T]) setErr(err error) *QueryBuilder[T] {
	if q.err == nil {
		q.err = err
	}
	return q
}

// whereSQL соединяет условия через AND/OR; число ? и аргументов
// проверит squirrel при сборке SQL
func (q *QueryBuilder[T]) whereSQL() (string, []interface{}) {
	if len(q.conds) == 0 {
		return "", nil
	}

	var sb strings.Builder
	var args []interface{}

	for i, c := range q.conds {
		if i > 0 {
			if c.or {
				sb.WriteString(" OR ")
			} else {
				sb.WriteString(" AND ")
			}
		}
		sb.WriteString(c.expr)
		args = append(args, c.args...)
	}

	return sb.String(), args
}

// build собирает SELECT с колонками cols; forceLimit подставляет LIMIT 1
// независимо от Limit билдера (для терминальной One), сохраняя Offset.
// Ошибку билдера или несоответствие ? и аргументов вернёт здесь
func (q *QueryBuilder[T]) build(cols string, forceLimit bool) (string, []interface{}, error) {
	if q.err != nil {
		return "", nil, q.err
	}
	if q.mapper == nil {
		return "", nil, errors.New("query: билдер создан без маппера")
	}

	b := q.mapper.selectB(cols)
	if where, args := q.whereSQL(); where != "" {
		b = b.Where(sq.Expr(where, args...))
	}
	if len(q.orderBys) > 0 {
		b = b.OrderBy(strings.Join(q.orderBys, ", "))
	}
	if forceLimit {
		b = b.Limit(1)
		if q.hasOffset {
			b = b.Offset(q.offset)
		}
	} else {
		if q.hasLimit {
			b = b.Limit(q.limit)
		}
		if q.hasOffset {
			b = b.Offset(q.offset)
		}
	}

	return b.ToSql()
}

// SQL собирает итоговый SELECT и аргументы через squirrel, не выполняя
// запрос
func (q *QueryBuilder[T]) SQL() (string, []interface{}, error) {
	return q.build("*", false)
}

// Find выполняет собранный запрос и сканирует строки в срез сущностей.
// Запрос идёт через Executor — внутри WithinTx он попадает в транзакцию
func (q *QueryBuilder[T]) Find(ctx context.Context) ([]T, error) {
	query, args, err := q.SQL()
	if err != nil {
		return nil, err
	}
	rows, err := q.mapper.Executor(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return q.mapper.scanRows(rows)
}

// One выполняет запрос и возвращает первую строку; при пустом результате —
// ошибка "entity not found". LIMIT 1 подставляется автоматически,
// независимо от Limit билдера — лишние строки не выберутся
func (q *QueryBuilder[T]) One(ctx context.Context) (*T, error) {
	query, args, err := q.build("*", true)
	if err != nil {
		return nil, err
	}
	rows, err := q.mapper.Executor(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entities, err := q.mapper.scanRows(rows)
	if err != nil {
		return nil, err
	}
	if len(entities) == 0 {
		return nil, fmt.Errorf("entity not found")
	}
	return &entities[0], nil
}

// Count выполняет SELECT COUNT(*) с теми же условиями WHERE;
// ORDER BY/LIMIT/OFFSET игнорируются
func (q *QueryBuilder[T]) Count(ctx context.Context) (int, error) {
	if q.err != nil {
		return 0, q.err
	}
	if q.mapper == nil {
		return 0, errors.New("query: билдер создан без маппера")
	}

	b := q.mapper.selectB("COUNT(*)")
	if where, args := q.whereSQL(); where != "" {
		b = b.Where(sq.Expr(where, args...))
	}
	query, sqlArgs, err := b.ToSql()
	if err != nil {
		return 0, err
	}

	var count int
	if err := q.mapper.Executor(ctx).QueryRowContext(ctx, query, sqlArgs...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}
