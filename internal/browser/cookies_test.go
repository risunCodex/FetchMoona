package browser

import (
	"sync"
	"testing"
)

func TestPoolConcurrentGetRecordSuccessFailure(t *testing.T) {
	pool := NewPool()

	// Add accounts for a domain
	const numAccounts = 20
	ids := make([]string, numAccounts)
	for i := 0; i < numAccounts; i++ {
		cookieRaw := "sessionid=test_session_" + string(rune('a'+i%26)) + "; csrftoken=csrf_" + string(rune('0'+i%10))
		id, err := pool.Add("instagram.com", cookieRaw)
		if err != nil {
			t.Fatalf("Add(account %d): %v", i, err)
		}
		ids[i] = id
	}

	// Concurrent goroutines doing Get + RecordSuccess/RecordFailure
	var wg sync.WaitGroup
	const concurrency = 50
	const rounds = 100

	for g := 0; g < concurrency; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				acc, ok := pool.Get("instagram.com")
				if !ok {
					t.Errorf("worker %d round %d: Get returned false", worker, r)
					return
				}
				if acc.ID == "" {
					t.Errorf("worker %d round %d: empty account ID", worker, r)
					return
				}
				// Alternate success/failure to exercise both paths
				if r%3 == 0 {
					pool.RecordFailure(acc.ID)
				} else {
					pool.RecordSuccess(acc.ID)
				}
			}
		}(g)
	}
	wg.Wait()

	// Verify all accounts still exist
	for _, id := range ids {
		acc, ok := pool.GetByID(id)
		if !ok || acc == nil {
			t.Errorf("account %s missing after concurrent use", id)
		}
	}
}

func TestPoolGetReturnsCopy(t *testing.T) {
	pool := NewPool()
	id, err := pool.Add("example.com", "sessionid=abc; csrftoken=xyz")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}

	acc1, ok := pool.Get("example.com")
	if !ok {
		t.Fatal("Get returned false")
	}

	// Modify the returned copy
	acc1.ID = "modified"

	// Get again — should have original ID
	acc2, ok := pool.Get("example.com")
	if !ok {
		t.Fatal("second Get returned false")
	}
	if acc2.ID == "modified" {
		t.Error("Get did not return a copy — mutation leaked into pool")
	}
	if acc2.ID != id {
		t.Errorf("second Get ID = %q, want %q", acc2.ID, id)
	}
}

func TestPoolRemove(t *testing.T) {
	pool := NewPool()
	id, _ := pool.Add("test.com", "cookie=test")

	if !pool.Remove(id) {
		t.Error("Remove returned false for existing account")
	}
	if pool.Remove(id) {
		t.Error("Remove returned true for already-removed account")
	}
	_, ok := pool.Get("test.com")
	if ok {
		t.Error("Get returned true after removing only account")
	}
}

func TestPoolList(t *testing.T) {
	pool := NewPool()
	pool.Add("a.com", "x=1")
	pool.Add("b.com", "y=2")

	accounts := pool.List()
	if len(accounts) != 2 {
		t.Errorf("List length = %d, want 2", len(accounts))
	}
}
