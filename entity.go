package datamapper

import "time"

// Entity — необязательная базовая структура для сущностей проекта.
// Сущность НЕ обязана её встраивать: BaseMapper требует лишь,
// чтобы у структуры было экспортируемое поле ID uint.
type Entity struct {
	ID        uint      `db:"id"`
	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`
}
