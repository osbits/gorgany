package provider

import (
	"fmt"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/event"
	"github.com/osbits/gorgany/v2/log"
)

type EventProvider struct {
	subs []subscription
}

type subscription struct {
	event string
	ctor  func() core.ISubscriber
	async bool
}

func NewEventProvider() *EventProvider {
	return &EventProvider{subs: make([]subscription, 0)}
}

// RegisterSubscriber добавляет sync подписку с фабрикой подписчика.
func (p *EventProvider) RegisterSubscriber(eventName string, ctor func() core.ISubscriber) {
	p.subs = append(p.subs, subscription{event: eventName, ctor: ctor, async: false})
}

func (p *EventProvider) RegisterAsyncSubscriber(eventName string, ctor func() core.ISubscriber) {
	p.subs = append(p.subs, subscription{event: eventName, ctor: ctor, async: true})
}

func (p *EventProvider) Register(c core.IContainer) {
	c.SingletonLazy(func() core.IEventBus {
		return event.NewEventBus()
	})
}

// Boot wires every registered subscriber onto the event bus.
//
// It satisfies core.IProvider, which has no error return, so an unrecoverable
// wiring failure panics — an app that boots with its subscribers silently
// missing is worse than one that refuses to boot. The fallible work lives in
// boot() so it can be asserted on directly.
func (p *EventProvider) Boot(c core.IContainer) {
	if err := p.boot(c); err != nil {
		panic(err)
	}
}

func (p *EventProvider) boot(c core.IContainer) error {
	var bus core.IEventBus
	if err := c.Make(&bus); err != nil {
		return fmt.Errorf("event Boot: cannot Make EventBus: %w", err)
	}

	subscribed := make(map[string]bool, len(p.subs))
	for i, sub := range p.subs {
		if subscribed[sub.event] {
			log.Log().Warnf("event Boot: '%s' has more than one subscriber; the bus keeps one per event, so only the last one registered hears it", sub.event)
		}
		subscribed[sub.event] = true

		// Each subscriber is bound under a name of its own. The container keeps one binding
		// per type and name, so an unnamed one was always the subscriber registered last,
		// and every event went to it.
		name := fmt.Sprintf("event subscriber %d of %p", i, p)
		if err := c.NamedTransientLazy(name, sub.ctor); err != nil {
			return fmt.Errorf("event Boot: cannot bind the subscriber of '%s': %w", sub.event, err)
		}
		var inst core.ISubscriber
		if err := c.NamedResolve(&inst, name); err != nil {
			return fmt.Errorf("event Boot: cannot make the subscriber of '%s': %w", sub.event, err)
		}

		if sub.async {
			if err := bus.SubscribeAsync(sub.event, inst); err != nil {
				return fmt.Errorf("event Boot: SubscribeAsync '%s': %w", sub.event, err)
			}
		} else {
			if err := bus.Subscribe(sub.event, inst); err != nil {
				return fmt.Errorf("event Boot: Subscribe '%s': %w", sub.event, err)
			}
		}
	}
	return nil
}
