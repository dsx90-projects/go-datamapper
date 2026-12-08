package datamapper

import (
	"sync"
)

// IdentityMap — кэш точечных загрузок по (таблица, ID). В него кладут
// сущности FindByID, Insert и Update; FindByID отдаёт закэшированный
// указатель вместо запроса, поэтому для точечных загрузок одна строка
// БД — один экземпляр в памяти.
//
// Списковые выборки (FindAll, FindWhere, Query, FindWith) идут мимо
// кэша и каждый раз возвращают свежие копии строк — единство
// экземпляра гарантируется только для точечных загрузок.
type IdentityMap struct {
	mu    sync.RWMutex
	store map[string]map[uint]interface{}
}

// NewIdentityMap создает новый IdentityMap
func NewIdentityMap() *IdentityMap {
	return &IdentityMap{
		store: make(map[string]map[uint]interface{}),
	}
}

// Get получает сущность из кэша
func (im *IdentityMap) Get(table string, id uint) (interface{}, bool) {
	im.mu.RLock()
	defer im.mu.RUnlock()

	if tableMap, exists := im.store[table]; exists {
		if entity, found := tableMap[id]; found {
			return entity, true
		}
	}

	return nil, false
}

// Set сохраняет сущность в кэше
func (im *IdentityMap) Set(table string, id uint, entity interface{}) {
	im.mu.Lock()
	defer im.mu.Unlock()

	if _, exists := im.store[table]; !exists {
		im.store[table] = make(map[uint]interface{})
	}

	im.store[table][id] = entity
}

// Remove удаляет сущность из кэша
func (im *IdentityMap) Remove(table string, id uint) {
	im.mu.Lock()
	defer im.mu.Unlock()

	if tableMap, exists := im.store[table]; exists {
		delete(tableMap, id)
	}
}

// Clear очищает весь кэш
func (im *IdentityMap) Clear() {
	im.mu.Lock()
	defer im.mu.Unlock()

	im.store = make(map[string]map[uint]interface{})
}

// ClearTable очищает кэш для конкретной таблицы
func (im *IdentityMap) ClearTable(table string) {
	im.mu.Lock()
	defer im.mu.Unlock()

	delete(im.store, table)
}

// Size возвращает общее количество сущностей в кэше
func (im *IdentityMap) Size() int {
	im.mu.RLock()
	defer im.mu.RUnlock()

	count := 0
	for _, tableMap := range im.store {
		count += len(tableMap)
	}

	return count
}

// TableSize возвращает количество сущностей для конкретной таблицы
func (im *IdentityMap) TableSize(table string) int {
	im.mu.RLock()
	defer im.mu.RUnlock()

	if tableMap, exists := im.store[table]; exists {
		return len(tableMap)
	}

	return 0
}
