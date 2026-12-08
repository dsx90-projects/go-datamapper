// Package datamapper реализует паттерн Data Mapper — универсальный слой,
// разделяющий объекты предметной области и схему базы данных.
//
// Пакет ничего не знает о предметной области проекта: сущности и
// предметные запросы определяет сам проект-потребитель. В пакете —
// только механизм отображения структур на таблицы.
//
// Основные компоненты:
//
//   - Entity — необязательная базовая структура (ID, created_at,
//     updated_at); сущность может обойтись и без неё, достаточно
//     экспортируемого поля ID uint (entity.go)
//   - IdentityMap — кэш загруженных объектов по (таблица, ID),
//     гарантирующий один экземпляр строки в памяти (identity_map.go)
//   - Mapper[T] / BaseMapper[T] — обобщённый маппер с CRUD на
//     рефлексии и db-тегах полей (mapper.go)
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
//	func NewUserMapper(db *sql.DB, idMap *datamapper.IdentityMap) *UserMapper {
//	    return &UserMapper{
//	        BaseMapper: datamapper.NewBaseMapper[User](db, "users", idMap),
//	    }
//	}
//
//	mapper := NewUserMapper(db, datamapper.NewIdentityMap())
//
//	user := &User{Name: "John"}
//	if err := mapper.Insert(user); err != nil { ... }
//
//	found, err := mapper.FindByID(user.ID) // второй вызов возьмёт из IdentityMap
//
// Предметные запросы, не покрытые BaseMapper (агрегаты, UPDATE со
// спецификой), пишутся в доменном маппере через DB() и IDMap().
// Мапперы рассчитаны на PostgreSQL (плейсхолдеры $1, RETURNING id).
package datamapper
