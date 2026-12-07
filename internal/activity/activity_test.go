package activity

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStoreRingEvictionAndSince(t *testing.T) {
	s := NewStoreWithCapacity(3)
	id1 := s.RecordStart("shell", "c", "command=echo")
	s.RecordComplete(id1, StatusSucceeded, time.Millisecond, "", "ok")
	s.RecordClientConnected("my-client 0.1.0")
	if got := s.Count(); got != 3 {
		t.Fatalf("Count = %d, want 3", got)
	}
	// A 4th event evicts the oldest (the started event).
	s.RecordStart("read", "", "path=x")
	if got := s.Count(); got != 3 {
		t.Fatalf("Count after eviction = %d, want 3", got)
	}
	all := s.List(0, 0)
	if len(all) != 3 || all[0].Kind != KindToolCompleted || all[0].Seq != 2 {
		t.Fatalf("List(0) = %+v, want seq 2,3,4 chronological", all)
	}
	if all[2].Seq != 4 || all[2].Tool != "read" {
		t.Fatalf("newest event = %+v", all[2])
	}
	since := s.List(2, 0)
	if len(since) != 2 || since[0].Seq != 3 || since[1].Seq != 4 {
		t.Fatalf("List(2) = %+v, want seq 3,4", since)
	}
	if got := s.List(99, 0); got == nil || len(got) != 0 {
		t.Fatalf("List beyond latest = %#v, want non-nil empty", got)
	}
}

func TestStoreListLimitNewestWindow(t *testing.T) {
	s := NewStore()
	for i := 0; i < 5; i++ {
		id := s.RecordStart("shell", "", "")
		s.RecordComplete(id, StatusSucceeded, 0, "", "")
	}
	if got := s.List(0, 3); len(got) != 3 || got[0].Seq != 8 || got[2].Seq != 10 {
		t.Fatalf("List(0,3) = %+v, want newest window seq 8..10", got)
	}
	if got := s.List(0, 9999); len(got) != 10 {
		t.Fatalf("List with oversized limit = %d events, want 10", len(got))
	}
}

func TestStoreClearKeepsSeqAndClearsClients(t *testing.T) {
	s := NewStore()
	s.BindClient("sess-1", "my-client 0.1.0")
	id := s.RecordStart("shell", "my-client 0.1.0", "command=echo hi")
	s.RecordComplete(id, StatusSucceeded, 5*time.Millisecond, "", "hi")
	latest := s.LatestSeq()
	if latest != 2 {
		t.Fatalf("LatestSeq = %d, want 2", latest)
	}
	s.Clear()
	if s.Count() != 0 || s.LatestSeq() != latest {
		t.Fatalf("after Clear Count=%d LatestSeq=%d, want 0/%d", s.Count(), s.LatestSeq(), latest)
	}
	if c := s.ClientForSession("sess-1"); c != "" {
		t.Fatalf("client map not cleared, got %q", c)
	}
	// Completing a cleared call still records, with empty copied metadata.
	s.RecordComplete(id, StatusFailed, time.Millisecond, "boom", "")
	evs := s.List(latest, 0)
	if len(evs) != 1 || evs[0].Seq != latest+1 || evs[0].Kind != KindToolFailed || evs[0].Tool != "" {
		t.Fatalf("post-clear completion = %+v", evs)
	}
}

func TestStoreCompletionCopiesStartedMetadata(t *testing.T) {
	s := NewStore()
	id := s.RecordStart("write", "my-client 0.1.0", "path=a.txt")
	s.RecordComplete(id, StatusSucceeded, 123*time.Millisecond, "", "wrote")
	evs := s.List(0, 0)
	if len(evs) != 2 {
		t.Fatalf("events = %+v, want started+completed", evs)
	}
	done := evs[1]
	if done.Kind != KindToolCompleted || done.Tool != "write" || done.Client != "my-client 0.1.0" ||
		done.ArgsSummary != "path=a.txt" || done.DurationMS != 123 || done.ResultSummary != "wrote" {
		t.Fatalf("completion = %+v", done)
	}
	if evs[0].Status != StatusRunning || evs[0].ID != id || done.ID != id {
		t.Fatalf("started/completion ids/status = %+v / %+v", evs[0], done)
	}
}

func TestStoreConcurrentUse(t *testing.T) {
	s := NewStore()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				id := s.RecordStart("shell", "", "")
				s.RecordComplete(id, StatusSucceeded, time.Millisecond, "", "")
				_ = s.List(0, 10)
				_ = s.Count()
			}
		}()
	}
	wg.Wait()
	if got := s.LatestSeq(); got != 800 {
		t.Fatalf("LatestSeq = %d, want 800", got)
	}
	if got := s.Count(); got != DefaultCapacity {
		t.Fatalf("Count = %d, want %d", got, DefaultCapacity)
	}
}

func TestSummarizeArgumentsTruncatesAndSorts(t *testing.T) {
	long := strings.Repeat("x", 1000)
	got := SummarizeArguments([]byte(`{"path":"a.txt","content":"` + long + `","n":3}`))
	if strings.Contains(got, long) {
		t.Fatalf("summary stores long content verbatim: %q…", got[:80])
	}
	if !strings.Contains(got, "…(1000 chars)") {
		t.Fatalf("summary = %q, want truncation suffix with original length", got)
	}
	if !strings.HasPrefix(got, "content=") {
		t.Fatalf("summary not sorted by key: %q", got)
	}
	if strings.Contains(got, `"`) && strings.Contains(got, "path=") {
		// String values are rendered unquoted; a quote would mean raw JSON leaked.
		t.Fatalf("summary looks like raw JSON: %q", got)
	}
	if got := SummarizeArguments(nil); got != "" {
		t.Fatalf("SummarizeArguments(nil) = %q, want empty", got)
	}
	if got := SummarizeArguments([]byte(`{not json`)); got != "{not json" {
		t.Fatalf("SummarizeArguments(invalid) = %q, want capped raw fallback", got)
	}
}
