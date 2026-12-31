package gateway

import (
	"context"
	"crypto/ed25519"
	"errors"
	"sync"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

type Conn struct {
	ID           string
	TouchpointID string
	OwnerDept    string
	Scope        string
	Kind         string
	Builtin      bool
	pubMu        sync.RWMutex
	PublicKey    ed25519.PublicKey
	State        string
	CreatedAtMs  int64
	CertIdentity string
	CertSerial   string

	stream pb.TouchpointCore_ChannelServer
	sendCh chan *pb.CoreMessage
	done   chan struct{}
	once   sync.Once
	cancel context.CancelFunc

	mu              sync.Mutex
	lastHeartbeatMs int64
	lastCreditSent  int32
	lastActionSent  string
	cmdSeq          int64
	pendingSkills   map[string]chan *pb.TouchpointMessage
	receiptWaiters  map[string][]chan *pb.Receipt
	ackWaiters      map[string]chan *pb.Ack
	receiptsRouted  int
	ackedCommandSeq int64
	creditGranted   int64
	creditConsumed  int64
	grantSeq        int64
	eventsReceived  int64
	eventsInvalid   int64
	lastLagMs       int64
	lastQueueDepth  int32
	lastCredits     int32
}

func (c *Conn) publicKey() ed25519.PublicKey {
	c.pubMu.RLock()
	defer c.pubMu.RUnlock()
	return append(ed25519.PublicKey(nil), c.PublicKey...)
}

func (c *Conn) setPublicKey(pub ed25519.PublicKey) {
	c.pubMu.Lock()
	c.PublicKey = append(ed25519.PublicKey(nil), pub...)
	c.pubMu.Unlock()
}

func (c *Conn) close() {
	c.once.Do(func() {
		close(c.done)
		if c.cancel != nil {
			c.cancel()
		}
	})
}

func (c *Conn) send(msg *pb.CoreMessage) error {
	select {
	case c.sendCh <- msg:
		return nil
	case <-c.done:
		return errors.New("connection closed")
	}
}

func (c *Conn) getState() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.State
}

func (c *Conn) nextCmdSeq() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cmdSeq++
	return c.cmdSeq
}

func (c *Conn) addWaiter(key string, ch chan *pb.Receipt) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.receiptWaiters[key] = append(c.receiptWaiters[key], ch)
}

func (c *Conn) removeWaiter(key string, ch chan *pb.Receipt) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.receiptWaiters[key]
	for i, w := range list {
		if w == ch {
			c.receiptWaiters[key] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(c.receiptWaiters[key]) == 0 {
		delete(c.receiptWaiters, key)
	}
}

func (c *Conn) addAckWaiter(cmdID string, ch chan *pb.Ack) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ackWaiters == nil {
		c.ackWaiters = map[string]chan *pb.Ack{}
	}
	c.ackWaiters[cmdID] = ch
}

func (c *Conn) removeAckWaiter(cmdID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.ackWaiters, cmdID)
}

func (c *Conn) inflightCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, list := range c.receiptWaiters {
		n += len(list)
	}
	return n
}
