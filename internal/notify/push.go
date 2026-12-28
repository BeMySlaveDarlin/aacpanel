package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	queueSize   = 256
	workers     = 4
	sendTimeout = 15 * time.Second
	attempts    = 3
	retryPause  = 3 * time.Second
	retryCap    = time.Minute
	ttlNormal   = time.Hour
	ttlCritical = 6 * time.Hour
	topicMax    = 32
)

// Severity is the importance of a notification.
type Severity string

const (
	Info     Severity = "info"
	Warning  Severity = "warning"
	Critical Severity = "critical"
)

// PluginRelations carries optional links reported with a plugin event.
type PluginRelations struct {
	Branch        string `json:"branch,omitempty"`
	ExternalKey   string `json:"externalKey,omitempty"`
	Repo          string `json:"repo,omitempty"`
	SessionPrompt string `json:"sessionPrompt,omitempty"`
}

// PluginPush carries plugin deep-link metadata inside a push payload so the
// frontend can open the plugin row or a linked session or registry task.
type PluginPush struct {
	Instance    string           `json:"instance"`
	Plugin      string           `json:"plugin"`
	Contour     string           `json:"contour"`
	Event       string           `json:"event"`
	Key         string           `json:"key"`
	View        string           `json:"view,omitempty"`
	ViewArgs    map[string]any   `json:"viewArgs,omitempty"`
	URL         string           `json:"url,omitempty"`
	Relations   *PluginRelations `json:"relations,omitempty"`
	Session     string           `json:"session,omitempty"`
	TaskProject int              `json:"taskProject,omitempty"`
	TaskNumber  int64            `json:"taskNumber,omitempty"`
}

// Message is a notification as the person will see it.
type Message struct {
	Title    string
	Body     string
	Tag      string
	Severity Severity
	Session  string
	// Act is the act of the session the push is about, which a tap opens the
	// conversation on: a task left for the person's hands, a step of a chain
	// among them. Empty for the rest.
	Act string
	// Screen overrides the panel path opened on tap (for example, a plugin view).
	Screen string
	// Link is an external https:// URL opened on tap separately from the panel screen.
	Link string
	// Watch lists extra viewing keys checked alongside Session to suppress
	// pushes on devices already looking at the target screen.
	Watch []string
	// Plugin carries structured metadata for plugin event pushes.
	Plugin *PluginPush

	// Kind, Source and Back are what each device's choice is read against:
	// what the push says, where from, and whether it says a fall is over.
	Kind   string
	Source Source
	Back   bool
	// Forwarded marks a notification received from a connected panel so it
	// never enters this panel's own peer outbox.
	Forwarded bool
	// PluginDefaultOff marks a plugin event whose manifest and instance baseline
	// is off, so a device receives it only when its own choice enables it.
	PluginDefaultOff bool
}

func (m Message) valid() error {
	if strings.TrimSpace(m.Title) == "" {
		return errors.New("a push with no title")
	}
	if strings.TrimSpace(m.Body) == "" {
		return errors.New("a push with no body: a notification that has to be opened to be read is useless")
	}
	return nil
}

func (m Message) ttl() time.Duration {
	if m.Severity == Critical {
		return ttlCritical
	}
	return ttlNormal
}

// screen is the panel address a tap on the notification opens: the screen of
// the session the push is about, on the act it names, and nothing for the
// rest — those only bring the panel up. A chain stays open for hours where it
// was posted, so the end of the feed is not where its step is.
func (m Message) screen() string {
	if m.Screen != "" {
		return m.Screen
	}
	if m.Session == "" {
		return ""
	}
	screen := "/app?session=" + url.QueryEscape(m.Session)
	if m.Act != "" {
		screen += "&act=" + url.QueryEscape(m.Act)
	}
	return screen
}

func (m Message) urgency() string {
	switch m.Severity {
	case Critical:
		return "high"
	case Info:
		return "low"
	default:
		return "normal"
	}
}

// Subscription is a device subscription as the browser returned it.
type Subscription struct {
	Device   int64
	Endpoint string
	P256dh   []byte
	Auth     []byte
}

// Validate checks what came from the browser.
func (s Subscription) Validate() error {
	if _, err := origin(s.Endpoint); err != nil {
		return err
	}
	if len(s.P256dh) != publicKeyLen {
		return fmt.Errorf("the device key is %d bytes long, %d expected", len(s.P256dh), publicKeyLen)
	}
	if len(s.Auth) != authLen {
		return fmt.Errorf("the subscription secret is %d bytes long, %d expected", len(s.Auth), authLen)
	}
	return nil
}

// Store is the storage of subscriptions and of the VAPID pair.
type Store interface {
	Subscriptions(ctx context.Context) ([]Subscription, error)
	DropSubscription(ctx context.Context, device int64) error
	SubscriptionSent(ctx context.Context, device int64, at time.Time) error
	SubscriptionFailed(ctx context.Context, device int64, reason string) error
	PushKeys(ctx context.Context) (private []byte, err error)
	SavePushKeys(ctx context.Context, private, public []byte) error
}

// DevicePrefs loads the push choices for a batch of devices in one lookup.
type DevicePrefs interface {
	PrefsForDevices(ctx context.Context, devices []int64) (map[int64]Prefs, error)
}

// Outbox records a local notification for connected main panels before
// per-device filtering, so a node without push subscriptions still publishes.
type Outbox func(Message)

// Sender sends notifications.
type Sender struct {
	store    Store
	contact  string
	client   *http.Client
	queue    chan Message
	views    Views
	prefs    DevicePrefs
	journal  Journal
	outbox   Outbox
	outboxMu sync.Mutex

	ready    chan struct{}
	once     sync.Once
	keys     *Keys
	wait     func(context.Context, time.Duration) bool
	devMu    sync.Mutex
	byDev    map[int64]chan deviceDelivery
	deviceWG sync.WaitGroup
}

// UsePrefs plugs in per-device push choices checked before each delivery.
func (s *Sender) UsePrefs(p DevicePrefs) { s.prefs = p }

// UseOutbox plugs in the peer event outbox hook invoked before delivery filtering.
func (s *Sender) UseOutbox(fn Outbox) { s.outbox = fn }

// UseHTTPClient sets the HTTP client used to post pushes.
func (s *Sender) UseHTTPClient(c *http.Client) {
	if c != nil {
		s.client = c
	}
}

func (s *Sender) sleep(ctx context.Context, d time.Duration) bool {
	if s.wait != nil {
		return s.wait(ctx, d)
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// New builds a sender for the given owner contact.
func New(store Store, contact string) *Sender {
	return &Sender{
		store:   store,
		contact: contact,
		client:  &http.Client{Timeout: sendTimeout},
		queue:   make(chan Message, queueSize),
		ready:   make(chan struct{}),
	}
}

type deviceDelivery struct {
	ctx     context.Context
	sub     Subscription
	m       Message
	payload []byte
	done    chan struct{}
}

// Run brings up the keys and serves the queue.
func (s *Sender) Run(ctx context.Context) {
	if err := s.loadKeys(ctx); err != nil {
		if ctx.Err() == nil {
			log.Printf("notify: the VAPID keys did not arrive, pushes are off: %v", err)
		}
		return
	}

	var dispatchWG sync.WaitGroup
	for range workers {
		dispatchWG.Add(1)
		go func() {
			defer dispatchWG.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case m := <-s.queue:
					s.dispatch(ctx, m, false)
				}
			}
		}()
	}
	dispatchWG.Wait()
	s.deviceWG.Wait()
}

// enqueue hands one message to its device's own queue and lazy goroutine so a
// hung endpoint never pins shared workers or delays other devices.
func (s *Sender) enqueue(item deviceDelivery) {
	id := item.sub.Device
	s.devMu.Lock()
	if s.byDev == nil {
		s.byDev = map[int64]chan deviceDelivery{}
	}
	q, ok := s.byDev[id]
	if !ok {
		q = make(chan deviceDelivery, queueSize)
		s.byDev[id] = q
		s.deviceWG.Add(1)
		go s.runDevice(id, q)
	}
	select {
	case q <- item:
	default:
		log.Printf("notify: device %d push queue is full, dropping %q", id, item.m.Title)
		if item.done != nil {
			close(item.done)
		}
	}
	s.devMu.Unlock()
}

func (s *Sender) runDevice(device int64, q chan deviceDelivery) {
	defer s.deviceWG.Done()
	for {
		select {
		case d := <-q:
			if d.ctx.Err() == nil {
				s.deliverTo(d.ctx, d.sub, d.m, d.payload)
			}
			if d.done != nil {
				close(d.done)
			}
		default:
			s.devMu.Lock()
			if len(q) == 0 {
				if s.byDev[device] == q {
					delete(s.byDev, device)
				}
				s.devMu.Unlock()
				return
			}
			s.devMu.Unlock()
		}
	}
}

func (s *Sender) dispatch(ctx context.Context, m Message, wait bool) func() {
	targets, payload := s.prepare(ctx, m)
	if len(targets) == 0 {
		return nil
	}
	var done []chan struct{}
	if wait {
		done = make([]chan struct{}, len(targets))
	}
	for i, sub := range targets {
		item := deviceDelivery{ctx: ctx, sub: sub, m: m, payload: payload}
		if wait {
			ch := make(chan struct{})
			done[i] = ch
			item.done = ch
		}
		s.enqueue(item)
	}
	if !wait {
		return nil
	}
	return func() {
		for _, ch := range done {
			<-ch
		}
	}
}

func (s *Sender) loadKeys(ctx context.Context) error {
	if s.Ready() {
		return nil
	}
	delay := 2 * time.Second
	for {
		keys, err := s.fetchKeys(ctx)
		if err == nil {
			s.keys = keys
			s.once.Do(func() {
				close(s.ready)
				log.Printf("notify: pushes are ready, key %s…", keys.PublicBase64()[:12])
			})
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("notify: %v; retrying in %s", err, delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		if delay *= 2; delay > 30*time.Second {
			delay = 30 * time.Second
		}
	}
}

func (s *Sender) fetchKeys(ctx context.Context) (*Keys, error) {
	der, err := s.store.PushKeys(ctx)
	if err != nil {
		return nil, err
	}
	if len(der) > 0 {
		return LoadKeys(der)
	}

	keys, err := NewKeys()
	if err != nil {
		return nil, err
	}
	if err := s.store.SavePushKeys(ctx, keys.PrivateDER, keys.Public); err != nil {
		return nil, err
	}
	der, err = s.store.PushKeys(ctx)
	if err != nil {
		return nil, err
	}
	return LoadKeys(der)
}

// PublicKey returns the applicationServerKey for the frontend.
func (s *Sender) PublicKey() string {
	select {
	case <-s.ready:
		return s.keys.PublicBase64()
	default:
		return ""
	}
}

// Ready reports whether subscribing and sending are possible yet.
func (s *Sender) Ready() bool {
	select {
	case <-s.ready:
		return true
	default:
		return false
	}
}

// Send queues a notification and returns at once.
func (s *Sender) Send(m Message) {
	if err := m.valid(); err != nil {
		log.Printf("notify: %v (%q)", err, m.Title)
		return
	}
	select {
	case s.queue <- m:
	default:
		log.Printf("notify: the push queue is full, the notification was dropped: %s", m.Title)
	}
	// Enqueue local delivery first so slow outbox writes never stall it, and
	// serialize outbox inserts so row ids match commit order.
	if s.outbox != nil && !m.Forwarded && m.Tag != "test" {
		s.outboxMu.Lock()
		s.outbox(m)
		s.outboxMu.Unlock()
	}
}

func (s *Sender) devicePrefs(ctx context.Context, subs []Subscription) map[int64]Prefs {
	if s.prefs == nil {
		return nil
	}
	ids := make([]int64, len(subs))
	for i, sub := range subs {
		ids[i] = sub.Device
	}
	askCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	got, err := s.prefs.PrefsForDevices(askCtx, ids)
	if err != nil {
		log.Printf("notify: the choice of pushes is not readable, every push goes: %v", err)
		return nil
	}
	if got == nil {
		return map[int64]Prefs{}
	}
	return got
}

func (s *Sender) prepare(ctx context.Context, m Message) ([]Subscription, []byte) {
	listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	subs, err := s.store.Subscriptions(listCtx)
	cancel()
	if err != nil {
		log.Printf("notify: the subscription list: %v", err)
		return nil, nil
	}
	if len(subs) == 0 {
		return nil, nil
	}

	prefsByDevice := s.devicePrefs(ctx, subs)
	seen := s.watching(ctx, m)
	targets := make([]Subscription, 0, len(subs))
	for _, sub := range subs {
		if prefsByDevice != nil && !prefsByDevice[sub.Device].Allows(m) {
			log.Printf("notify: device %d quiet by choice — not sending %q", sub.Device, m.Title)
			continue
		}
		if seen[sub.Device] {
			log.Printf("notify: device %d is looking at session %s — not sending %q", sub.Device, m.Session, m.Title)
			continue
		}
		targets = append(targets, sub)
	}
	if len(targets) == 0 {
		return nil, nil
	}
	payload, err := payloadOf(m)
	if err != nil {
		log.Printf("notify: assembling the notification: %v", err)
		return nil, nil
	}
	return targets, payload
}

func (s *Sender) deliver(ctx context.Context, m Message) {
	if wait := s.dispatch(ctx, m, true); wait != nil {
		wait()
	}
}

// payloadOf is the body of a push as the worker on the device reads it.
func payloadOf(m Message) ([]byte, error) {
	fields := map[string]any{
		"title":    m.Title,
		"body":     m.Body,
		"tag":      m.Tag,
		"severity": string(m.Severity),
		"ts":       time.Now().Unix(),
	}
	if screen := m.screen(); screen != "" {
		fields["url"] = screen
	}
	if m.Link != "" {
		fields["link"] = m.Link
	}
	if q := quietOf(m.Kind, m.Source); q != nil {
		fields["quiet"] = q
	}
	if m.Plugin != nil {
		fields["plugin"] = m.Plugin
	}
	raw, err := json.Marshal(fields)
	if err != nil || len(raw) <= maxPayload {
		return raw, err
	}
	// Truncate on the marshaled payload rather than raw string length because
	// multi-byte UTF-8 and JSON escapes (such as & in links) both count against
	// the Web Push record limit.
	runes := []rune(m.Body)
	lo, hi := 0, len(runes)
	var best []byte
	for lo <= hi {
		mid := lo + (hi-lo)/2
		fields["body"] = string(runes[:mid]) + "…"
		cand, merr := json.Marshal(fields)
		if merr != nil {
			return nil, merr
		}
		if len(cand) <= maxPayload {
			best = cand
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if best != nil {
		return best, nil
	}
	return raw, nil
}

func (s *Sender) deliverTo(ctx context.Context, sub Subscription, m Message, payload []byte) {
	for attempt := 1; attempt <= attempts; attempt++ {
		status, retryAfter, err := s.post(ctx, sub, m, payload)
		switch {
		case err != nil:
			s.note(ctx, sub.Device, fmt.Sprintf("sending: %v", err))
			log.Printf("notify: device %d, attempt %d: %v", sub.Device, attempt, err)

		case status == http.StatusNotFound || status == http.StatusGone:
			log.Printf("notify: the subscription of device %d is dead (%d), removing it", sub.Device, status)
			dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			if err := s.store.DropSubscription(dropCtx, sub.Device); err != nil {
				log.Printf("notify: deleting the subscription of %d: %v", sub.Device, err)
			}
			s.bury(dropCtx, sub.Device, status)
			cancel()
			return

		case status == http.StatusTooManyRequests || status >= 500:
			pause := retryPause
			if retryAfter > 0 {
				pause = min(retryAfter, retryCap)
			}
			s.note(ctx, sub.Device, fmt.Sprintf("answer %d", status))
			if attempt == attempts {
				break
			}
			log.Printf("notify: device %d, answer %d, retrying in %s", sub.Device, status, pause)
			if !s.sleep(ctx, pause) {
				return
			}
			continue

		case status >= 200 && status < 300:
			sentCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := s.store.SubscriptionSent(sentCtx, sub.Device, time.Now()); err != nil {
				log.Printf("notify: marking the delivery to %d: %v", sub.Device, err)
			}
			cancel()
			return

		default:
			log.Printf("notify: device %d, the push service answered %d — a retry will not help", sub.Device, status)
			s.note(ctx, sub.Device, fmt.Sprintf("answer %d", status))
			return
		}

		if attempt == attempts {
			break
		}
		if !s.sleep(ctx, retryPause) {
			return
		}
	}
	log.Printf("notify: device %d, the delivery failed in %d attempts", sub.Device, attempts)
}

func (s *Sender) post(ctx context.Context, sub Subscription, m Message, payload []byte) (int, time.Duration, error) {
	if !s.Ready() {
		return 0, 0, errors.New("the VAPID keys are not ready")
	}
	body, err := encrypt(payload, sub)
	if err != nil {
		return 0, 0, err
	}
	auth, err := s.keys.authorization(sub.Endpoint, s.contact, time.Now())
	if err != nil {
		return 0, 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(m.ttl().Seconds())))
	req.Header.Set("Urgency", m.urgency())
	if topic := topicOf(m.Tag); topic != "" {
		req.Header.Set("Topic", topic)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer func() {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}()

	var retry time.Duration
	if v := resp.Header.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
			retry = time.Duration(secs) * time.Second
		}
	}
	return resp.StatusCode, retry, nil
}

const domainPush = "push"

// UseJournal plugs in the memory of reasons: a subscription the push service
// declared dead is written down there.
func (s *Sender) UseJournal(j Journal) { s.journal = j }

// bury writes down that the push service declared the subscription dead. The
// row itself is removed right after, and the screen of the device still says
// "on" — the browser side is alive — so this note is the only trace of when
// and why a device stopped getting pushes. It is kept under the key of the
// device, and the next death of the same device overwrites it; the tracker
// leaves it alone, as nobody reports on this domain.
func (s *Sender) bury(ctx context.Context, device int64, status int) {
	if s.journal == nil {
		return
	}
	e := Event{
		Key:      "push:" + strconv.FormatInt(device, 10),
		Domain:   domainPush,
		Title:    fmt.Sprintf("device %d lost its push subscription", device),
		Body:     fmt.Sprintf("the push service answered %d, the subscription was removed", status),
		Severity: Warning,
	}
	if err := s.journal.Raise(ctx, e); err != nil {
		log.Printf("notify: the death of the subscription of %d was not written down: %v", device, err)
	}
}

func (s *Sender) note(ctx context.Context, device int64, reason string) {
	noteCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.store.SubscriptionFailed(noteCtx, device, reason); err != nil {
		log.Printf("notify: marking the failure of %d: %v", device, err)
	}
}

func topicOf(tag string) string {
	var b strings.Builder
	for _, r := range tag {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
		if b.Len() >= topicMax {
			break
		}
	}
	return b.String()
}
