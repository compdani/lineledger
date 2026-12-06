package apiv1

import (
	"sync"
	"time"
)

// Keep the per-process throttle bounded even under a stream of unique guesses.
const maxRateBuckets = 65536

type requestLimits struct {
	mu      sync.Mutex
	buckets map[string]rateBucket
	sweptAt time.Time
}

type rateBucket struct {
	end   time.Time
	count int
}

func newRequestLimits() *requestLimits {
	return &requestLimits{buckets: make(map[string]rateBucket)}
}

func (l *requestLimits) take(ip, raw string, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.sweptAt) >= time.Minute {
		for key, bucket := range l.buckets {
			if !now.Before(bucket.end) {
				delete(l.buckets, key)
			}
		}
		l.sweptAt = now
	}

	if retry := l.hit("ip:"+ip, 120, now); retry > 0 {
		return retry
	}
	if raw == "" {
		return l.hit("missing:"+ip, 60, now)
	}
	return l.hit("key:"+digest(raw), 60, now)
}

func (l *requestLimits) hit(key string, maxCount int, now time.Time) int {
	bucket, exists := l.buckets[key]
	if !exists && len(l.buckets) >= maxRateBuckets {
		return 60
	}
	if !now.Before(bucket.end) {
		bucket = rateBucket{end: now.Add(time.Minute)}
	}
	if bucket.count >= maxCount {
		return int((bucket.end.Sub(now) + time.Second - 1) / time.Second)
	}
	bucket.count++
	l.buckets[key] = bucket
	return 0
}
