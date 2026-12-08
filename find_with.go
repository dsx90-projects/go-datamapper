package datamapper

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// ChildLoader — источник дочерних сущностей для FindWith: одним батчем
// возвращает детей, чей ключ входит в ids. Источник не обязан быть
// SQL-таблицей: интерфейс реализуют DBLoader поверх BaseMapper, загрузчик
// внешнего API и тестовые заглушки. Транспортные детали (таймауты,
// ретраи) — забота реализации; поставляемый DBLoader сам режет длинные
// списки id на батчи IN-запросов, своим загрузчикам проекты режут
// списки по необходимости.
//
// Сущности из ChildLoader в IdentityMap не попадают: списковые выборки,
// как и FindAll/FindWhere, идут мимо кэша.
type ChildLoader[C any] interface {
	LoadByParentIDs(ctx context.Context, ids []uint) ([]C, error)
}

// dbLoader — ChildLoader поверх SQL-таблицы BaseMapper. Маппер может быть
// привязан к любому Store, в том числе к другой БД с другим диалектом
type dbLoader[C any] struct {
	m  *BaseMapper[C]
	fk string // колонка внешнего ключа в таблице ребёнка
}

// DBLoader возвращает ChildLoader для SQL-таблицы маппера, где детей
// отбирает условие fk IN (id родителей). fk — имя колонки в таблице
// ребёнка ("user_id" для связи с пользователями)
func DBLoader[C any](m *BaseMapper[C], fk string) ChildLoader[C] {
	return &dbLoader[C]{m: m, fk: fk}
}

// inChunkSize — максимум id в одном IN-запросе: заведомо ниже лимитов
// плейсхолдеров всех драйверов (SQLite 32766, MySQL 65535)
const inChunkSize = 500

// LoadByParentIDs выбирает детей запросами WHERE fk IN (?, ?, ...),
// разрезая длинный список id на батчи по inChunkSize
func (l *dbLoader[C]) LoadByParentIDs(ctx context.Context, ids []uint) ([]C, error) {
	var out []C
	for start := 0; start < len(ids); start += inChunkSize {
		chunk := ids[start:min(start+inChunkSize, len(ids))]

		args := make([]interface{}, len(chunk))
		var ph strings.Builder
		for i, id := range chunk {
			if i > 0 {
				ph.WriteByte(',')
			}
			ph.WriteByte('?')
			args[i] = id
		}
		part, err := l.m.FindWhere(ctx, l.fk+" IN ("+ph.String()+")", args...)
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

// FindWith загружает дочерние сущности для выборки родителей одним
// батчем и раскладывает результат по полю каждого родителя — вместо
// запроса на каждого родителя (N+1) выполняется один запрос на связь.
// Источник детей — любой ChildLoader: SQL-таблица через DBLoader (в том
// числе из другой БД), внешний API, тестовая заглушка.
//
//	users, err := userMapper.Query().Where("is_active = ?", true).Find(ctx)
//	users, err = datamapper.FindWith(ctx, users,
//	    datamapper.DBLoader(orderMapper.BaseMapper, "user_id"),
//	    func(o Order) uint { return o.UserID },
//	    "Orders")
//
// keyOf — функция, возвращающая id родителя из дочерней сущности;
// field — имя поля родителя-приёмника. Поле должно быть срезом []C
// или []*C и помечаться тегом `db:"-"`, чтобы не считаться колонкой.
// С поле []*C вложенные уровни можно догружать цепочкой: срез детей
// собирается из родителей, передаётся следующим FindWith — изменения
// по указателям видны в исходном графе. Родители без детей получают
// nil-срез. Ошибки конфигурации обнаруживаются до обращения к источнику.
//
// Порядок: собрать id родителей → проверить поле-приёмник → загрузить
// детей одним батчем → сгруппировать по keyOf → разложить по полям.
func FindWith[P, C any](ctx context.Context, parents []P, src ChildLoader[C],
	keyOf func(C) uint, field string) ([]P, error) {

	if len(parents) == 0 {
		return parents, nil
	}
	if src == nil {
		return nil, errors.New("findwith: источник дочерних сущностей не задан")
	}
	if keyOf == nil {
		return nil, errors.New("findwith: функция keyOf не задана")
	}
	if field == "" {
		return nil, errors.New("findwith: не задано поле-приёмник")
	}

	pv := reflect.ValueOf(parents)

	// Шаг 1: id родителей (поле, отображаемое на колонку id — uint)
	ids := make([]uint, len(parents))
	for i := range parents {
		sv, err := parentStruct(pv.Index(i))
		if err != nil {
			return nil, err
		}
		f, ok := idField(sv)
		if !ok {
			return nil, errors.New("findwith: у родителя нет поля ID uint (колонка id)")
		}
		ids[i] = uint(f.Uint())
	}

	// Шаг 2 (проверка до загрузки): поле-приёмник первого родителя должно
	// быть срезом []C или []*C — иначе ошибка конфигурации обошлась бы
	// походом в БД или HTTP. Остальные родители того же типа, проверки
	// достаточно одного раза
	var zero C
	childType := reflect.TypeOf(zero)
	valueTargets := reflect.SliceOf(childType)
	ptrTargets := reflect.SliceOf(reflect.PointerTo(childType))

	sv0, err := parentStruct(pv.Index(0))
	if err != nil {
		return nil, err
	}
	fv0 := sv0.FieldByName(field)
	if !fv0.IsValid() {
		return nil, fmt.Errorf("findwith: у родителя нет поля %q", field)
	}
	if !fv0.CanSet() {
		return nil, fmt.Errorf("findwith: поле %q не экспортировано", field)
	}
	if fv0.Type() != valueTargets && fv0.Type() != ptrTargets {
		return nil, fmt.Errorf("findwith: поле %q должно быть []%s или []*%s, получено %s",
			field, childType, childType, fv0.Type())
	}
	usePointers := fv0.Type() == ptrTargets

	// Шаг 3: дети одним батчем из любого источника
	children, err := src.LoadByParentIDs(ctx, ids)
	if err != nil {
		return nil, err
	}

	// Шаг 4: группировка по значению ключа
	byParent := make(map[uint][]C, len(ids))
	for i := range children {
		pid := keyOf(children[i])
		byParent[pid] = append(byParent[pid], children[i])
	}

	// Шаг 5: разложить по полям родителей. Для []*C в поле уходят
	// указатели на элементы групп — вложенные уровни, догруженные позже
	// по этим срезам, видны в исходном графе родителей
	for i := range parents {
		sv, err := parentStruct(pv.Index(i))
		if err != nil {
			return nil, err
		}
		kids := byParent[ids[i]]
		if usePointers {
			ptrs := reflect.MakeSlice(ptrTargets, len(kids), len(kids))
			for j := range kids {
				ptrs.Index(j).Set(reflect.ValueOf(&kids[j]))
			}
			sv.FieldByName(field).Set(ptrs)
		} else {
			sv.FieldByName(field).Set(reflect.ValueOf(kids))
		}
	}
	return parents, nil
}

// parentStruct возвращает структуру родителя: элемент среза []P либо
// разыменованный элемент []*P; nil-указатель родителя — ошибка
func parentStruct(v reflect.Value) (reflect.Value, error) {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return reflect.Value{}, errors.New("findwith: nil-указатель родителя")
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return reflect.Value{}, errors.New("findwith: родитель должен быть структурой или указателем на структуру")
	}
	return v, nil
}
