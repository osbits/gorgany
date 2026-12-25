package event

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/err"
)

type SubscriptionConfig struct {
	subscriber core.ISubscriber
	async      bool
}

func NewEventBus() core.IEventBus {
	return &EventBus{
		waitGroup:   new(sync.WaitGroup),
		subscribers: make(map[string][]SubscriptionConfig),
	}
}

// EventBus is a registry of subscribers keyed by event name. An event goes to every subscriber
// of its name.
type EventBus struct {
	// mutex guards subscribers. It is an RWMutex because Publish only reads, and Publish
	// is the hot path — every published event took the write lock before, when it took a
	// lock at all.
	mutex     sync.RWMutex
	waitGroup *sync.WaitGroup
	// The slices are never changed in place: Publish goes through one without the lock.
	subscribers map[string][]SubscriptionConfig
}

func (thiz *EventBus) Subscribe(event string, subscriber core.ISubscriber) error {
	return thiz.subscribe(event, subscriber, false)
}

func (thiz *EventBus) SubscribeAsync(event string, subscriber core.ISubscriber) error {
	return thiz.subscribe(event, subscriber, true)
}

// subscribe validates before taking the lock, then writes.
//
// Both exported forms used to validate *inside* the critical section and `return` from it
// without unlocking:
//
//	thiz.mutex.Lock()
//	if rtSubscriber.Kind() != reflect.Pointer {
//	    return errors.New(...)   // still holding the lock
//	}
//
// One non-pointer subscriber and every later Subscribe, SubscribeAsync and Unsubscribe
// blocked forever. Validating first means the locked section cannot return early at all,
// which is the same reason Container.storeBinding exists.
//
// A subscriber that is subscribed again stays one, and gets the new delivery. Two of a type without
// fields are the same one, since Go gives them one address.
func (thiz *EventBus) subscribe(event string, subscriber core.ISubscriber, async bool) error {
	if err := validateSubscriber(subscriber); err != nil {
		return err
	}

	thiz.mutex.Lock()
	defer thiz.mutex.Unlock()

	config := SubscriptionConfig{subscriber: subscriber, async: async}
	subscribed := slices.Clone(thiz.subscribers[event])
	for i := range subscribed {
		if subscribed[i].subscriber == subscriber {
			subscribed[i] = config
			thiz.subscribers[event] = subscribed
			return nil
		}
	}
	thiz.subscribers[event] = append(subscribed, config)

	return nil
}

// validateSubscriber rejects a subscriber the bus cannot dispatch to.
//
// The nil check is not decoration: reflect.TypeOf(nil) returns nil, so the Kind() call
// below panicked on Subscribe(event, nil) — a nil-pointer dereference where an error was
// obviously intended.
func validateSubscriber(subscriber core.ISubscriber) error {
	if subscriber == nil {
		return errors.New("event_bus: Subscriber must not be nil")
	}

	if reflect.TypeOf(subscriber).Kind() != reflect.Pointer {
		return errors.New("event_bus: Subscriber must be a pointer")
	}

	return nil
}

// Publish dispatches an event to its subscribers, in the order they subscribed. They read args with
// core.EventArgs. Each has maps of its own, since asynchronous ones run at the same time as others and
// the publisher. The values in them are shared.
//
// An asynchronous subscriber outlives the call, and so its context is not cancelled with ctx. The
// context of a request is, as soon as the response is written, and the subscriber's queries
// failed then.
//
// The map read used to happen with no lock held at all, while every write held one — a data
// race the race detector reports at event_bus.go:40 against :67. On a Go map that can
// escalate to `fatal error: concurrent map read and map write`, which is a runtime fatal:
// RecoveryMiddleware cannot catch it, so it takes the process down rather than the request.
//
// The lock is released before the subscriber runs. Holding it across Handle would serialise
// every publish behind the slowest handler, and a handler that subscribes or unsubscribes
// would deadlock — the mistake this file already made once, and the one Container.bind made.
func (thiz *EventBus) Publish(ctx context.Context, event string, args ...map[string]any) error {
	subscribed := thiz.lookup(event)
	if len(subscribed) == 0 {
		return fmt.Errorf("event_bus: subscription `%s` not found", event)
	}

	if ctx == nil { // it was passed on as it is before
		ctx = context.Background()
	}
	contexts := make([]context.Context, len(subscribed)) // before the first one could change args
	for i := range subscribed {
		copied := make([]map[string]any, len(args))
		for j, arg := range args {
			copied[j] = maps.Clone(arg)
		}
		contexts[i] = core.WithEventArgs(ctx, copied)
	}
	for i, config := range subscribed {
		if config.async {
			thiz.doPublishAsync(context.WithoutCancel(contexts[i]), config.subscriber)
		} else {
			config.subscriber.Handle(contexts[i])
		}
	}
	return nil
}

// lookup reads the subscriptions of one event under the read lock.
func (thiz *EventBus) lookup(event string) []SubscriptionConfig {
	thiz.mutex.RLock()
	defer thiz.mutex.RUnlock()

	return thiz.subscribers[event]
}

func (thiz *EventBus) Unsubscribe(key string) {
	thiz.mutex.Lock()
	defer thiz.mutex.Unlock()

	delete(thiz.subscribers, key)
}

func (thiz *EventBus) WaitAsync() {
	thiz.waitGroup.Wait()
}

func (thiz *EventBus) doPublishAsync(ctx context.Context, subscriber core.ISubscriber) {
	thiz.waitGroup.Add(1)
	go func() {
		// recover() first, then Done(). The old order called Done() before recovering,
		// which works — recover is valid anywhere in the deferred function — but it meant
		// WaitAsync could return while a panicking handler was still unwinding.
		defer func() {
			if r := recover(); r != nil {
				err.HandleErrorWithStacktrace(r)
			}
			thiz.waitGroup.Done()
		}()

		subscriber.Handle(ctx)
	}()
}
