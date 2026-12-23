package relay

import (
	"sync"
	"time"
)

type tokenBucket struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newTokenBucket(rate float64, burst int) *tokenBucket {
	if rate <= 0 {
		rate = 10
	}
	if burst <= 0 {
		burst = 20
	}
	return &tokenBucket{
		rate:   rate,
		burst:  float64(burst),
		tokens: float64(burst),
		last:   time.Now(),
	}
}

func (b *tokenBucket) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * b.rate
		if b.tokens > b.burst {
			b.tokens = b.burst
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type dataLimiter struct {
	mu sync.Mutex

	frameRate   float64
	frameBurst  float64
	frameTokens float64

	byteRate   float64
	byteBurst  float64
	byteTokens float64

	last time.Time
}

func newDataLimiter(frameRate float64, frameBurst int, byteRate float64, byteBurst int) *dataLimiter {
	if frameRate <= 0 {
		frameRate = 2000
	}
	if frameBurst <= 0 {
		frameBurst = 4000
	}
	if byteRate <= 0 {
		byteRate = 4 << 20
	}
	if byteBurst <= 0 {
		byteBurst = 8 << 20
	}
	return &dataLimiter{
		frameRate:   frameRate,
		frameBurst:  float64(frameBurst),
		frameTokens: float64(frameBurst),
		byteRate:    byteRate,
		byteBurst:   float64(byteBurst),
		byteTokens:  float64(byteBurst),
		last:        time.Now(),
	}
}

func (l *dataLimiter) Allow(payloadLen int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if elapsed := now.Sub(l.last).Seconds(); elapsed > 0 {
		l.frameTokens += elapsed * l.frameRate
		if l.frameTokens > l.frameBurst {
			l.frameTokens = l.frameBurst
		}
		l.byteTokens += elapsed * l.byteRate
		if l.byteTokens > l.byteBurst {
			l.byteTokens = l.byteBurst
		}
		l.last = now
	}
	if l.frameTokens < 1 || l.byteTokens < float64(payloadLen) {
		return false
	}
	l.frameTokens--
	l.byteTokens -= float64(payloadLen)
	return true
}

type frameQueue struct {
	ch chan Frame
}

func newFrameQueue(capacity int) *frameQueue {
	if capacity <= 0 {
		capacity = 32
	}
	return &frameQueue{ch: make(chan Frame, capacity)}
}

func (q *frameQueue) Push(frame Frame) bool {
	select {
	case q.ch <- frame:
		return true
	default:
		return false
	}
}

func (q *frameQueue) Pop(done <-chan struct{}) (Frame, bool) {
	select {
	case frame := <-q.ch:
		return frame, true
	case <-done:
		return Frame{}, false
	}
}
