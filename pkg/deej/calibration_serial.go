package deej

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/omriharel/deej/pkg/deej/util"
)

// the parts of SerialIO that the calibration needs (ADR-0007): raw value subscriptions, suspending move
// events and requesting a resync. They live here to keep serial.go changes small

// size of a raw subscriber's buffer. Controllers send ~100 lines per second, so this holds a couple of seconds
const rawSubscriberBuffer = 256

// rawFeed distributes raw samples to subscribers without ever blocking the publisher
type rawFeed struct {
	lock        sync.Mutex
	subscribers []chan RawSample

	// number of subscribers, readable without the lock so that the hot path stays cheap when nobody listens
	count int32
}

func (f *rawFeed) active() bool {
	return atomic.LoadInt32(&f.count) > 0
}

func (f *rawFeed) subscribe() (<-chan RawSample, func()) {
	ch := make(chan RawSample, rawSubscriberBuffer)

	f.lock.Lock()
	f.subscribers = append(f.subscribers, ch)
	atomic.StoreInt32(&f.count, int32(len(f.subscribers)))
	f.lock.Unlock()

	unsubscribe := func() {
		f.lock.Lock()
		defer f.lock.Unlock()

		for i, other := range f.subscribers {
			if other == ch {
				f.subscribers = append(f.subscribers[:i:i], f.subscribers[i+1:]...)
				break
			}
		}

		atomic.StoreInt32(&f.count, int32(len(f.subscribers)))
	}

	return ch, unsubscribe
}

// publish hands the sample to every subscriber whose buffer has room. Subscribers that fall behind miss samples
func (f *rawFeed) publish(sample RawSample) {
	f.lock.Lock()
	defer f.lock.Unlock()

	for _, ch := range f.subscribers {
		select {
		case ch <- sample:
		default:
		}
	}
}

// SubscribeToRawValues returns a buffered channel receiving every parsed line as raw 0..1023 values, together
// with a function that ends the subscription. Delivery never blocks the serial reader: a subscriber that
// doesn't keep up loses samples. The Values slices are shared between subscribers and must be treated as read-only
func (sio *SerialIO) SubscribeToRawValues() (<-chan RawSample, func()) {
	return sio.raw.subscribe()
}

// SetMoveEventsSuspended stops (or resumes) slider move events. While suspended, sliders don't change any
// volumes. Resuming makes the next line re-emit all sliders, so volumes catch up with wherever the sliders are
func (sio *SerialIO) SetMoveEventsSuspended(suspended bool) {
	if suspended {
		atomic.StoreInt32(&sio.moveSuspended, 1)
		return
	}

	atomic.StoreInt32(&sio.moveSuspended, 0)
	sio.RequestResync()
}

// RequestResync makes the next line re-emit move events for all sliders
func (sio *SerialIO) RequestResync() {
	atomic.StoreInt32(&sio.resyncRequested, 1)
}

func (sio *SerialIO) moveEventsSuspended() bool {
	return atomic.LoadInt32(&sio.moveSuspended) == 1
}

// publishRaw is called by handleLine with the raw values of a line, only if someone is subscribed
func (sio *SerialIO) publishRaw(values []int) {
	sio.raw.publish(RawSample{At: time.Now(), Values: values})
}

// volumeScalar turns a raw slider reading into the volume deej applies: calibration (if the slider has one),
// two points of precision, then the complement of 1.0 if sliders are inverted. handleLine and the settings
// page's live bars both use it, so they always agree
func volumeScalar(calibration *Calibration, sliderIdx int, raw int, invert bool) float32 {
	value := util.NormalizeScalar(calibration.Scalar(sliderIdx, raw))

	if invert {
		value = 1 - value
	}

	return value
}
