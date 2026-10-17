package gui

import (
	"encoding/json"
	"sync"
)

// hub distributes events to the connected pages. Publishing never blocks, no matter how slow a page is:
// every client keeps only the latest message per event name (all events describe a state, so the latest one
// is all that counts) and is woken through a channel of size one

type hubClient struct {
	lock    sync.Mutex
	pending map[string][]byte
	order   []string
	wake    chan struct{}
}

func newHubClient() *hubClient {
	return &hubClient{pending: map[string][]byte{}, wake: make(chan struct{}, 1)}
}

func (c *hubClient) push(name string, data []byte) {
	c.lock.Lock()

	if _, queued := c.pending[name]; !queued {
		c.order = append(c.order, name)
	}

	c.pending[name] = data
	c.lock.Unlock()

	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// message is one event ready to be written to the stream
type message struct {
	name string
	data []byte
}

// take returns and clears everything that is waiting, oldest event name first
func (c *hubClient) take() []message {
	c.lock.Lock()
	defer c.lock.Unlock()

	if len(c.order) == 0 {
		return nil
	}

	out := make([]message, 0, len(c.order))
	for _, name := range c.order {
		out = append(out, message{name: name, data: c.pending[name]})
	}

	c.pending = map[string][]byte{}
	c.order = nil

	return out
}

type hub struct {
	lock    sync.Mutex
	clients map[*hubClient]struct{}

	// called (without the lock) when the number of clients goes from 0 to 1 and from 1 to 0
	onActive func(active bool)
}

func newHub(onActive func(active bool)) *hub {
	return &hub{clients: map[*hubClient]struct{}{}, onActive: onActive}
}

// subscribe adds a client. initial messages are queued for it before it can see anything else
func (h *hub) subscribe(initial []message) (*hubClient, func()) {
	client := newHubClient()
	for _, m := range initial {
		client.push(m.name, m.data)
	}

	h.lock.Lock()
	h.clients[client] = struct{}{}
	first := len(h.clients) == 1
	h.lock.Unlock()

	if first && h.onActive != nil {
		h.onActive(true)
	}

	var once sync.Once

	return client, func() {
		once.Do(func() {
			h.lock.Lock()
			delete(h.clients, client)
			last := len(h.clients) == 0
			h.lock.Unlock()

			if last && h.onActive != nil {
				h.onActive(false)
			}
		})
	}
}

// publish sends data (JSON-encoded) under the event name to all clients. It never blocks
func (h *hub) publish(name string, data interface{}) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return
	}

	h.publishRaw(name, encoded)
}

func (h *hub) publishRaw(name string, encoded []byte) {
	h.lock.Lock()
	clients := make([]*hubClient, 0, len(h.clients))
	for client := range h.clients {
		clients = append(clients, client)
	}
	h.lock.Unlock()

	for _, client := range clients {
		client.push(name, encoded)
	}
}

func (h *hub) count() int {
	h.lock.Lock()
	defer h.lock.Unlock()

	return len(h.clients)
}
