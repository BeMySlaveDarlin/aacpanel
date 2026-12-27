package notify

import (
	"context"
	"crypto/ecdh"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memStore struct {
	mu      sync.Mutex
	subs    []Subscription
	private []byte
	public  []byte

	dropped []int64
	sent    []int64
	failed  []string
	saves   int
}

func (m *memStore) Subscriptions(context.Context) ([]Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Subscription(nil), m.subs...), nil
}

func (m *memStore) DropSubscription(_ context.Context, device int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dropped = append(m.dropped, device)
	for i := range m.subs {
		if m.subs[i].Device == device {
			m.subs = append(m.subs[:i], m.subs[i+1:]...)
			break
		}
	}
	return nil
}

func (m *memStore) SubscriptionSent(_ context.Context, device int64, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, device)
	return nil
}

func (m *memStore) SubscriptionFailed(_ context.Context, device int64, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failed = append(m.failed, strconv.FormatInt(device, 10)+": "+reason)
	return nil
}

func (m *memStore) PushKeys(context.Context) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.private, nil
}

func (m *memStore) SavePushKeys(_ context.Context, private, public []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saves++
	if m.private == nil {
		m.private, m.public = private, public
	}
	return nil
}

func (m *memStore) counts() (dropped, sent, failed int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.dropped), len(m.sent), len(m.failed)
}

func stand(t *testing.T, handler http.HandlerFunc) (*Sender, *memStore, *ecdh.PrivateKey) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)

	sub, uaPrivate := testSubscription(t)
	sub.Device = 1
	sub.Endpoint = srv.URL + "/push/1"

	store := &memStore{subs: []Subscription{sub}}
	s := New(store, "mailto:owner@example.net")
	s.client = srv.Client()
	s.client.Timeout = 5 * time.Second

	if err := s.loadKeys(context.Background()); err != nil {
		t.Fatalf("the keys: %v", err)
	}
	return s, store, uaPrivate
}

func testMessage() Message {
	return Message{
		Title:    "shop stopped",
		Body:     "5 containers affected",
		Tag:      "container:shop",
		Severity: Critical,
	}
}

func TestDeliverSendsReadablePush(t *testing.T) {
	var (
		gotAuth, gotEncoding, gotTTL, gotUrgency, gotTopic string
		gotBody                                            []byte
	)
	s, store, uaPrivate := stand(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotEncoding = r.Header.Get("Content-Encoding")
		gotTTL = r.Header.Get("TTL")
		gotUrgency = r.Header.Get("Urgency")
		gotTopic = r.Header.Get("Topic")
		gotBody, _ = readAll(r)
		w.WriteHeader(http.StatusCreated)
	})

	s.deliver(context.Background(), testMessage())

	if gotEncoding != "aes128gcm" {
		t.Fatalf("Content-Encoding: %q", gotEncoding)
	}
	if len(gotAuth) < 8 || gotAuth[:8] != "vapid t=" {
		t.Fatalf("Authorization: %q", gotAuth)
	}
	if ttl, err := strconv.Atoi(gotTTL); err != nil || ttl != int(ttlCritical.Seconds()) {
		t.Fatalf("TTL: %q", gotTTL)
	}
	if gotUrgency != "high" {
		t.Fatalf("Urgency: %q — a critical one must travel urgent", gotUrgency)
	}
	if gotTopic != "containershop" {
		t.Fatalf("Topic: %q", gotTopic)
	}

	plain, err := decryptAsDevice(t, gotBody, uaPrivate, store.subs[0].Auth)
	if err != nil {
		t.Fatalf("the device did not decrypt the push: %v", err)
	}
	var payload struct {
		Title, Body, Tag, URL, Severity string
	}
	if err := json.Unmarshal(plain, &payload); err != nil {
		t.Fatalf("the body is not JSON: %v (%s)", err, plain)
	}
	if payload.Title != "shop stopped" || payload.Body != "5 containers affected" {
		t.Fatalf("the push does not carry the gist: %+v", payload)
	}
	if payload.Severity != "critical" {
		t.Fatalf("the severity is lost: %+v", payload)
	}
	if payload.URL != "" {
		t.Fatalf("the push carried a link to follow: %+v", payload)
	}

	if _, sent, _ := store.counts(); sent != 1 {
		t.Fatalf("a successful delivery is not marked: %d", sent)
	}

}

func TestDeliverDropsDeadSubscription(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusGone} {
		calls := 0
		s, store, _ := stand(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(code)
		})
		journal := newJournal()
		s.UseJournal(journal)

		s.deliver(context.Background(), testMessage())

		dropped, sent, _ := store.counts()
		if dropped != 1 {
			t.Fatalf("code %d: the subscription is not removed", code)
		}
		if sent != 0 {
			t.Fatalf("code %d: the delivery is marked successful", code)
		}
		if calls != 1 {
			t.Fatalf("code %d: %d attempts, there is no point retrying a dead subscription", code, calls)
		}

		note, ok := journal.rows["push:1"]
		if !ok {
			t.Fatalf("code %d: the death is not written down — the row is gone and the screen of the device still says \"on\", nothing else says when the device stopped getting pushes: %v", code, journal.rows)
		}
		if !strings.Contains(note.Body, strconv.Itoa(code)) {
			t.Errorf("code %d: the note does not say what the push service answered: %q", code, note.Body)
		}
		if note.Domain != domainPush {
			t.Errorf("code %d: the note is filed under %q — the tracker clears any domain somebody reports on", code, note.Domain)
		}
	}
}

func TestDeliverWithoutJournalStillDropsDeadSubscription(t *testing.T) {
	s, store, _ := stand(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
	})

	s.deliver(context.Background(), testMessage())

	if dropped, _, _ := store.counts(); dropped != 1 {
		t.Fatal("without a database for the notes the subscription is not removed")
	}
}

func TestDeliverRetriesOnTooManyRequests(t *testing.T) {
	calls := 0
	s, store, _ := stand(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})

	var waits []time.Duration
	s.wait = func(_ context.Context, d time.Duration) bool {
		waits = append(waits, d)
		return true
	}
	s.deliver(context.Background(), testMessage())

	if calls != 2 {
		t.Fatalf("%d attempts, two expected", calls)
	}
	if len(waits) != 1 || waits[0] != time.Second {
		t.Fatalf("retry waits = %v, expected a single %s pause from Retry-After", waits, time.Second)
	}
	if dropped, sent, _ := store.counts(); sent != 1 || dropped != 0 {
		t.Fatalf("after the retry: %d deliveries, %d removals", sent, dropped)
	}
}

func TestDeliverDoesNotRetryClientErrors(t *testing.T) {
	calls := 0
	s, store, _ := stand(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
	})

	s.deliver(context.Background(), testMessage())

	if calls != 1 {
		t.Fatalf("%d attempts, there is no point retrying a 400", calls)
	}
	if dropped, sent, failed := store.counts(); dropped != 0 || sent != 0 || failed == 0 {
		t.Fatalf("the subscription is removed or the error is not recorded: %d %d %d", dropped, sent, failed)
	}
}

func TestSendDoesNotBlockCaller(t *testing.T) {
	hold := make(chan struct{})
	s, _, _ := stand(t, func(w http.ResponseWriter, r *http.Request) {
		<-hold
		w.WriteHeader(http.StatusCreated)
	})
	t.Cleanup(func() { close(hold) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range workers * 2 {
			s.Send(testMessage())
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Send blocked on a silent push service")
	}
}

func TestSendDropsOnFullQueue(t *testing.T) {
	s := New(&memStore{}, "mailto:owner@example.net")

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range queueSize + 10 {
			s.Send(testMessage())
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Send hung on a full queue — sending blocks whoever asks for it")
	}
	if len(s.queue) != queueSize {
		t.Fatalf("%d in the queue, the ceiling is %d", len(s.queue), queueSize)
	}
}

func TestSendRejectsEmptyMessage(t *testing.T) {
	s := New(&memStore{}, "mailto:owner@example.net")
	s.Send(Message{Title: "Attention"})
	s.Send(Message{Body: "something happened"})
	if len(s.queue) != 0 {
		t.Fatalf("empty notifications made it into the queue: %d", len(s.queue))
	}
}

func TestSendOutboxRunsWithoutSubscriptionsAndSkipsTestAndForwarded(t *testing.T) {
	s := New(&memStore{}, "mailto:owner@example.net")
	var got []string
	s.UseOutbox(func(m Message) { got = append(got, m.Tag) })
	s.Send(Message{Title: "Local", Body: "body", Tag: "ask:s1:1", Kind: KindAsk, Severity: Critical})
	s.Send(Message{Title: "Test", Body: "body", Tag: "test", Severity: Info})
	s.Send(Message{Title: "Peer", Body: "body", Tag: "2~ask:s2:1", Kind: KindAsk, Severity: Critical, Forwarded: true})
	if len(got) != 1 || got[0] != "ask:s1:1" {
		t.Fatalf("outbox saw %v, want [ask:s1:1]", got)
	}
}

func TestSendQueuesBeforeOutboxAndSerializesOutbox(t *testing.T) {
	s := New(&memStore{}, "mailto:owner@example.net")
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	s.UseOutbox(func(Message) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Send(Message{Title: "First", Body: "b", Tag: "ask:s1:1", Kind: KindAsk, Severity: Critical})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("outbox was not called")
	}
	// The message must already sit in the local queue while the outbox blocks.
	select {
	case m := <-s.queue:
		if m.Tag != "ask:s1:1" {
			t.Fatalf("unexpected queued tag %q", m.Tag)
		}
	default:
		close(release)
		t.Fatal("outbox blocked Send before the local message was queued")
	}
	close(release)
	<-done

	var active atomic.Int32
	var maxActive atomic.Int32
	s.UseOutbox(func(Message) {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		active.Add(-1)
	})
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Send(Message{Title: "Concurrent", Body: "b", Tag: "ask:s2:1", Kind: KindAsk, Severity: Critical})
		}()
	}
	wg.Wait()
	if maxActive.Load() != 1 {
		t.Fatalf("outbox ran concurrently (maxActive=%d), want 1", maxActive.Load())
	}
}

func TestKeysGeneratedOnceAndReused(t *testing.T) {
	store := &memStore{}
	first := New(store, "mailto:owner@example.net")
	if err := first.loadKeys(context.Background()); err != nil {
		t.Fatalf("the first start: %v", err)
	}

	second := New(store, "mailto:owner@example.net")
	if err := second.loadKeys(context.Background()); err != nil {
		t.Fatalf("the second start: %v", err)
	}

	if first.PublicKey() != second.PublicKey() {
		t.Fatal("the key changed on restart — every subscription would turn to garbage")
	}
	if store.saves != 1 {
		t.Fatalf("the pair was written %d times", store.saves)
	}
}

func readAll(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 1024)
	for {
		n, err := r.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			return buf, nil
		}
	}
}

func TestPushAboutASessionCarriesItsScreen(t *testing.T) {
	var gotBody []byte
	s, store, uaPrivate := stand(t, func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = readAll(r)
		w.WriteHeader(http.StatusCreated)
	})

	s.deliver(context.Background(), Message{
		Title: "Question · harness rework", Body: "Which way?", Tag: "ask:u-1:1",
		Severity: Critical, Session: "harness rework",
	})

	plain, err := decryptAsDevice(t, gotBody, uaPrivate, store.subs[0].Auth)
	if err != nil {
		t.Fatalf("the device did not decrypt the push: %v", err)
	}
	var payload struct{ URL string }
	if err := json.Unmarshal(plain, &payload); err != nil {
		t.Fatalf("the body is not JSON: %v (%s)", err, plain)
	}
	if payload.URL != "/app?session=harness+rework" {
		t.Fatalf("the push points at %q, expected the screen of the session — a tap lands on the home screen otherwise", payload.URL)
	}
}

type memPrefs struct {
	mu    sync.Mutex
	by    map[int64]Prefs
	err   error
	calls int
	ids   []int64
}

func (m *memPrefs) PrefsForDevices(_ context.Context, devices []int64) (map[int64]Prefs, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.ids = append([]int64(nil), devices...)
	if m.err != nil {
		return nil, m.err
	}
	out := make(map[int64]Prefs, len(devices))
	for _, id := range devices {
		out[id] = m.by[id]
	}
	return out, nil
}

func TestDeliverChecksEachDevicePrefsInOneLookup(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(srv.Close)

	sub1, _ := testSubscription(t)
	sub1.Device, sub1.Endpoint = 1, srv.URL+"/push/1"
	sub2, _ := testSubscription(t)
	sub2.Device, sub2.Endpoint = 2, srv.URL+"/push/2"

	s := New(&memStore{subs: []Subscription{sub1, sub2}}, "mailto:owner@example.net")
	s.UseHTTPClient(srv.Client())
	s.client.Timeout = 5 * time.Second
	if err := s.loadKeys(context.Background()); err != nil {
		t.Fatalf("the keys: %v", err)
	}
	reset := func() {
		mu.Lock()
		hits = map[string]int{}
		mu.Unlock()
	}
	got := func(path string) int {
		mu.Lock()
		defer mu.Unlock()
		return hits[path]
	}

	mp := &memPrefs{by: map[int64]Prefs{
		1: {Plugins: map[string]map[string]bool{"gh": {"ci": false, "pr": true}}},
		2: {Off: []string{KindDone}},
	}}
	s.UsePrefs(mp)

	// Device 1 gets KindDone; device 2 has it off. One batch lookup.
	s.deliver(context.Background(), Message{Title: "Turn", Body: "done", Tag: "done:a:1", Kind: KindDone})
	if got("/push/1") != 1 || got("/push/2") != 0 {
		t.Fatalf("done hits = dev1:%d dev2:%d, want 1/0", got("/push/1"), got("/push/2"))
	}
	if mp.calls != 1 || len(mp.ids) != 2 || mp.ids[0] != 1 || mp.ids[1] != 2 {
		t.Fatalf("PrefsForDevices called %d times with %v, want 1 call with [1 2]", mp.calls, mp.ids)
	}

	// Plugin event default off: only device 1 opted in.
	reset()
	s.deliver(context.Background(), Message{
		Title: "PR", Body: "merged", Tag: "plugin:gh:pr", Kind: KindPlugin,
		Plugin: &PluginPush{Instance: "gh", Event: "pr"}, PluginDefaultOff: true,
	})
	if got("/push/1") != 1 || got("/push/2") != 0 {
		t.Fatalf("plugin default-off hits = dev1:%d dev2:%d, want 1/0", got("/push/1"), got("/push/2"))
	}

	// Plugin event default on: device 1 opted out, device 2 inherits default on.
	reset()
	s.deliver(context.Background(), Message{
		Title: "CI", Body: "failed", Tag: "plugin:gh:ci", Kind: KindPlugin,
		Plugin: &PluginPush{Instance: "gh", Event: "ci"}, PluginDefaultOff: false,
	})
	if got("/push/1") != 0 || got("/push/2") != 1 {
		t.Fatalf("plugin default-on hits = dev1:%d dev2:%d, want 0/1", got("/push/1"), got("/push/2"))
	}

	// When both devices mute a kind, nothing is posted.
	reset()
	mp.by[1] = Prefs{Off: []string{KindDone}}
	s.deliver(context.Background(), Message{Title: "Turn", Body: "done", Tag: "done:a:2", Kind: KindDone})
	if got("/push/1") != 0 || got("/push/2") != 0 {
		t.Fatalf("both muted hits = dev1:%d dev2:%d, want 0/0", got("/push/1"), got("/push/2"))
	}

	// If prefs cannot be read, delivery fails open to every subscribed device.
	reset()
	mp.err = http.ErrServerClosed
	s.deliver(context.Background(), Message{Title: "Turn", Body: "done", Tag: "done:a:3", Kind: KindDone})
	if got("/push/1") != 1 || got("/push/2") != 1 {
		t.Fatalf("fail-open hits = dev1:%d dev2:%d, want 1/1", got("/push/1"), got("/push/2"))
	}
}

func TestDeliverDoesNotWaitForHungDevice(t *testing.T) {
	release := make(chan struct{})
	dev1Hit := make(chan struct{}, 1)
	dev2Done := make(chan struct{}, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/push/1" {
			select {
			case dev1Hit <- struct{}{}:
			default:
			}
			<-release
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.WriteHeader(http.StatusCreated)
		select {
		case dev2Done <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(srv.Close)

	sub1, _ := testSubscription(t)
	sub1.Device, sub1.Endpoint = 1, srv.URL+"/push/1"
	sub2, _ := testSubscription(t)
	sub2.Device, sub2.Endpoint = 2, srv.URL+"/push/2"

	s := New(&memStore{subs: []Subscription{sub1, sub2}}, "mailto:owner@example.net")
	s.UseHTTPClient(srv.Client())
	s.client.Timeout = 5 * time.Second
	if err := s.loadKeys(context.Background()); err != nil {
		t.Fatalf("the keys: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.deliver(context.Background(), testMessage())
	}()

	select {
	case <-dev1Hit:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("device 1 was never contacted")
	}

	select {
	case <-dev2Done:
	case <-time.After(500 * time.Millisecond):
		close(release)
		<-done
		t.Fatal("hung device 1 blocked delivery to healthy device 2")
	}

	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("deliver did not finish after releasing device 1")
	}
}

func TestRunDoesNotStarveHealthyDeviceAcrossMessages(t *testing.T) {
	release := make(chan struct{})
	dev1Hit := make(chan struct{}, 1)
	var mu sync.Mutex
	dev2Hits := 0
	allDev2 := make(chan struct{})
	total := workers * 2

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/push/1" {
			select {
			case dev1Hit <- struct{}{}:
			default:
			}
			<-release
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.WriteHeader(http.StatusCreated)
		mu.Lock()
		dev2Hits++
		if dev2Hits == total {
			close(allDev2)
		}
		mu.Unlock()
	}))
	t.Cleanup(srv.Close)

	sub1, _ := testSubscription(t)
	sub1.Device, sub1.Endpoint = 1, srv.URL+"/push/1"
	sub2, _ := testSubscription(t)
	sub2.Device, sub2.Endpoint = 2, srv.URL+"/push/2"

	s := New(&memStore{subs: []Subscription{sub1, sub2}}, "mailto:owner@example.net")
	s.UseHTTPClient(srv.Client())
	s.client.Timeout = 5 * time.Second
	if err := s.loadKeys(context.Background()); err != nil {
		t.Fatalf("the keys: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		s.Run(ctx)
	}()

	for range total {
		s.Send(testMessage())
	}

	select {
	case <-dev1Hit:
	case <-time.After(time.Second):
		cancel()
		close(release)
		t.Fatal("device 1 was never contacted")
	}

	select {
	case <-allDev2:
	case <-time.After(time.Second):
		cancel()
		close(release)
		<-runDone
		mu.Lock()
		got := dev2Hits
		mu.Unlock()
		t.Fatalf("device 2 got only %d/%d messages while device 1 hung", got, total)
	}

	cancel()
	close(release)
	select {
	case <-runDone:
	case <-time.After(time.Second):
		t.Fatal("Run did not exit after cancellation and release")
	}
}

type failingRoundTripper struct{ err error }

func (f failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, f.err
}

func TestDeliverDoesNotSleepAfterFinalFailedAttempt(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		retryHdr  string
		transport bool
		wantWait  time.Duration
	}{
		{name: "429 Retry-After 60s", status: http.StatusTooManyRequests, retryHdr: "60", wantWait: time.Minute},
		{name: "500 server error", status: http.StatusInternalServerError, wantWait: retryPause},
		{name: "transport error", transport: true, wantWait: retryPause},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			s, _, _ := stand(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if tc.retryHdr != "" {
					w.Header().Set("Retry-After", tc.retryHdr)
				}
				w.WriteHeader(tc.status)
			})
			if tc.transport {
				calls = 0
				s.client = &http.Client{Transport: failingRoundTripper{err: http.ErrHandlerTimeout}}
			}
			var waits []time.Duration
			s.wait = func(_ context.Context, d time.Duration) bool {
				waits = append(waits, d)
				return true
			}

			s.deliver(context.Background(), testMessage())

			if tc.transport {
				if len(waits) != attempts-1 {
					t.Fatalf("waits = %v, want %d pauses (no sleep after final attempt)", waits, attempts-1)
				}
			} else if calls != attempts {
				t.Fatalf("calls = %d, want %d", calls, attempts)
			}
			if len(waits) != attempts-1 {
				t.Fatalf("waits = %v, want %d pauses (no sleep after final attempt)", waits, attempts-1)
			}
			for i, d := range waits {
				if d != tc.wantWait {
					t.Fatalf("wait[%d] = %s, want %s", i, d, tc.wantWait)
				}
			}
		})
	}
}
