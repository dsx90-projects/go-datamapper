package datamapper_test

import (
	"sync"
	"testing"

	"github.com/dsx90-projects/go-datamapper"
)

func TestIdentityMapSetGet(t *testing.T) {
	im := datamapper.NewIdentityMap()
	user := &User{Name: "John"}

	im.Set("users", 1, user)

	got, found := im.Get("users", 1)
	if !found {
		t.Fatal("ожидали найти сущность в кэше")
	}
	if got != interface{}(user) {
		t.Fatal("из кэша вернулся другой указатель")
	}
}

func TestIdentityMapMiss(t *testing.T) {
	im := datamapper.NewIdentityMap()
	im.Set("users", 1, &User{Name: "John"})

	if _, found := im.Get("users", 2); found {
		t.Error("сущность с несуществующим ID не должна находиться")
	}
	if _, found := im.Get("orders", 1); found {
		t.Error("сущность из чужой таблицы не должна находиться")
	}
	if _, found := im.Get("users", 0); found {
		t.Error("пустой кэш не должен ничего возвращать")
	}
}

func TestIdentityMapOverwrite(t *testing.T) {
	im := datamapper.NewIdentityMap()
	first := &User{Name: "John"}
	second := &User{Name: "John (updated)"}

	im.Set("users", 1, first)
	im.Set("users", 1, second)

	got, found := im.Get("users", 1)
	if !found || got != interface{}(second) {
		t.Error("повторный Set должен перезаписать значение")
	}
	if im.TableSize("users") != 1 {
		t.Errorf("TableSize = %d, ожидалось 1", im.TableSize("users"))
	}
}

func TestIdentityMapRemove(t *testing.T) {
	im := datamapper.NewIdentityMap()
	im.Set("users", 1, &User{Name: "John"})

	im.Remove("users", 1)
	if _, found := im.Get("users", 1); found {
		t.Error("после Remove сущность не должна находиться")
	}

	// Remove несуществующего ключа не должен паниковать
	im.Remove("users", 999)
	im.Remove("nonexistent_table", 1)
}

func TestIdentityMapClearAndSizes(t *testing.T) {
	im := datamapper.NewIdentityMap()
	im.Set("users", 1, &User{})
	im.Set("users", 2, &User{})
	im.Set("products", 1, &Product{})

	if im.Size() != 3 {
		t.Errorf("Size = %d, ожидалось 3", im.Size())
	}
	if im.TableSize("users") != 2 {
		t.Errorf("TableSize(users) = %d, ожидалось 2", im.TableSize("users"))
	}
	if im.TableSize("orders") != 0 {
		t.Errorf("TableSize(orders) = %d, ожидалось 0", im.TableSize("orders"))
	}

	im.ClearTable("users")
	if im.TableSize("users") != 0 {
		t.Error("после ClearTable таблица должна быть пуста")
	}
	if im.Size() != 1 {
		t.Errorf("после ClearTable Size = %d, ожидалось 1", im.Size())
	}

	im.Clear()
	if im.Size() != 0 {
		t.Errorf("после Clear Size = %d, ожидалось 0", im.Size())
	}
}

func TestIdentityMapConcurrentAccess(t *testing.T) {
	im := datamapper.NewIdentityMap()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				im.Set("users", uint(i), &User{Name: "x"})
				im.Get("users", uint(i))
				im.Remove("users", uint(i))
				im.Size()
			}
		}()
	}
	wg.Wait()

	if im.Size() != 0 {
		t.Errorf("после конкурентного Set/Remove Size = %d, ожидалось 0", im.Size())
	}
}
