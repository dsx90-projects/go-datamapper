// Package datamapper реализует паттерн Data Mapper — универсальный слой,
// разделяющий объекты предметной области и хранилище данных.
//
// Пакет ничего не знает о предметной области проекта: сущности и
// предметные запросы определяет сам проект-потребитель. В пакете —
// только механизм отображения структур на хранилище.
//
// Основные компоненты:
//
//   - Store — точка входа: соединение с БД, диалект и общий
//     IdentityMap; WithinTx объединяет мапперы разных таблиц в одну
//     транзакцию с откатом при ошибке или панике (откат также очищает
//     IdentityMap, чтобы в кэше не остались фантомы) (store.go)
//   - Dialect — точка расширения по СУБД: формат плейсхолдеров и
//     способ вернуть сгенерированный id; готовые Postgres, MySQL,
//     SQLite (dialect.go)
//   - Entity — необязательная базовая структура (ID, created_at,
//     updated_at); сущность может обойтись и без неё, достаточно
//     поля, отображаемого на колонку id (uint); поля с тегом db:"-"
//     исключаются из SQL — там живут связанные сущности (entity.go)
//   - IdentityMap — кэш точечных загрузок (FindByID, Insert, Update)
//     по (таблица, ID): для точечных загрузок одна строка БД — один
//     экземпляр в памяти; списковые выборки идут мимо кэша
//     (identity_map.go)
//   - Mapper[T] / BaseMapper[T] — обобщённый маппер с CRUD на
//     рефлексии и db-тегах полей; колонки результата сопоставляются
//     полям по именам (порядок колонок в таблице не важен), Insert и
//     Update сами проставляют created_at/updated_at, SQL генерирует
//     билдер squirrel, выполнение идёт через Executor и автоматически
//     попадает в активную транзакцию (mapper.go)
//   - QueryBuilder — коннектор к squirrel: составные SELECT-запросы
//     цепочкой Where/AndWhere/OrWhere/OrderBy/Limit/Offset с
//     терминальными Find/One/Count/SQL (query.go)
//   - ChildLoader / DBLoader / FindWith — загрузка дочерних сущностей
//     одним батчем вместо N+1: FindWith делает один запрос (или один
//     вызов источника) на связь и раскладывает детей по полю родителя;
//     источник — любая реализация ChildLoader: SQL-таблица через
//     DBLoader (в том числе из другой БД), внешний API, тестовая
//     заглушка (find_with.go)
//
// Типичный проект подключает пакет так:
//
//	type User struct {
//	    datamapper.Entity
//	    Name string `db:"name"`
//	}
//
//	type UserMapper struct {
//	    *datamapper.BaseMapper[User]
//	}
//
//	func NewUserMapper(store *datamapper.Store) *UserMapper {
//	    return &UserMapper{
//	        BaseMapper: datamapper.NewBaseMapper[User](store, "users"),
//	    }
//	}
//
//	store := datamapper.NewStore(db, datamapper.Postgres)
//	mapper := NewUserMapper(store)
//
//	user := &User{Name: "John"}
//	if err := mapper.Insert(ctx, user); err != nil { ... }
//
//	found, err := mapper.FindByID(ctx, user.ID) // второй вызов возьмёт из IdentityMap
//
// Связанные сущности загружаются одним батчем вместо N+1; источник
// детей — SQL-таблица (в том числе из другой БД) или внешний API:
//
//	users, err = datamapper.FindWith(ctx, users,
//	    datamapper.DBLoader(orderMapper.BaseMapper, "user_id"),
//	    func(o Order) uint { return o.UserID },
//	    "Orders")
//
// Транзакция поверх нескольких таблиц — одна на все мапперы Store:
//
//	err := store.WithinTx(ctx, func(ctx context.Context) error {
//	    if err := userMapper.Insert(ctx, user); err != nil {
//	        return err // откат всей транзакции
//	    }
//	    return orderMapper.Insert(ctx, order) // nil — коммит
//	})
//
// Предметные запросы, не покрытые BaseMapper (агрегаты, UPDATE со
// спецификой), пишутся в доменном маппере через Executor(ctx) и IDMap().
// Для не-SQL хранилищ (Mongo, Elasticsearch) Store не подходит — для
// них пишутся отдельные мапперы поверх того же Mapper[T] и IdentityMap.
package datamapper
