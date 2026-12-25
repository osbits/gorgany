package core

import "context"

// ISubscriber defines the interface for event subscribers
type ISubscriber interface {
	// Handle processes the event with the given context. EventArgs(ctx) returns what the event
	// was published with.
	Handle(ctx context.Context)
}

// IEventBus defines the interface for event bus management
type IEventBus interface {
	// Subscribe adds a synchronous subscriber to an event
	Subscribe(event string, subscriber ISubscriber) error
	// SubscribeAsync adds an asynchronous subscriber to an event
	SubscribeAsync(event string, subscriber ISubscriber) error
	// Publish hands the event and its arguments to every subscriber, in the order they were
	// added. An event without a subscriber is an error.
	Publish(ctx context.Context, event string, args ...map[string]any) error
	// Unsubscribe removes all subscribers for an event
	Unsubscribe(event string)
	// WaitAsync waits for all asynchronous subscribers to complete
	WaitAsync()
}

type eventArgsKey struct{}

// WithEventArgs returns the context an event bus hands to its subscribers, which carries the
// arguments the event was published with.
func WithEventArgs(ctx context.Context, args []map[string]any) context.Context {
	return context.WithValue(ctx, eventArgsKey{}, args)
}

// EventArgs returns the arguments the event that is being handled was published with. It is empty
// outside a subscriber, and for an event published without any.
func EventArgs(ctx context.Context) []map[string]any {
	args, _ := ctx.Value(eventArgsKey{}).([]map[string]any)
	return args
}
