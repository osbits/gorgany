package service

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/stretchr/testify/require"
)

type lifetimeInitiator struct {
	calls   atomic.Int32
	payload []byte
}

func (s *lifetimeInitiator) Init() { s.calls.Add(1) }

// Each object is larger than the runtime's tiny, pointer-free allocation class,
// whose collection can legitimately be delayed by another object in its batch.
func newLifetimeInitiator() *lifetimeInitiator {
	return &lifetimeInitiator{payload: make([]byte, 8*1024)}
}

func collectUntil(t *testing.T, collected func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if collected() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("objects or initialization metadata remained reachable after garbage collection")
}

func initializationCount(c *Container) int {
	c.initializations.initMu.Lock()
	defer c.initializations.initMu.Unlock()
	return len(c.initializations.initOnceMap)
}

func TestContainerResetInitializesZeroValue(t *testing.T) {
	c := &Container{}
	c.Reset()
	object := newLifetimeInitiator()
	require.NoError(t, c.Make(object))
	require.NoError(t, c.Make(object))
	require.Equal(t, int32(1), object.calls.Load())
	require.NoError(t, c.SingletonLazy(func() *lifetimeInitiator { return object }))
	var resolved *lifetimeInitiator
	require.NoError(t, c.Resolve(&resolved))
	require.Same(t, object, resolved)
	require.Equal(t, int32(1), object.calls.Load())
}

func TestContainerCanBindItself(t *testing.T) {
	c := NewContainer()
	require.NoError(t, c.Singleton(func() core.IContainer { return c }))
	var resolved core.IContainer
	require.NoError(t, c.Resolve(&resolved))
	require.Same(t, c, resolved)
}

func TestContainerDoesNotRetainInitializedObjects(t *testing.T) {
	for _, mode := range []string{"Make", "Transient", "TransientLazy", "NamedTransient", "NamedTransientLazy"} {
		t.Run(mode, func(t *testing.T) {
			c := NewContainer()
			switch mode {
			case "Transient":
				require.NoError(t, c.Transient(newLifetimeInitiator))
			case "TransientLazy":
				require.NoError(t, c.TransientLazy(newLifetimeInitiator))
			case "NamedTransient":
				require.NoError(t, c.NamedTransient("request", newLifetimeInitiator))
			case "NamedTransientLazy":
				require.NoError(t, c.NamedTransientLazy("request", newLifetimeInitiator))
			}
			// Eager transient registration holds its initial instance in the
			// binding; subsequent resolutions must not add retained instances.
			registered := initializationCount(c)

			objects := func() []weak.Pointer[lifetimeInitiator] {
				objects := make([]weak.Pointer[lifetimeInitiator], 256)
				for i := range objects {
					var object *lifetimeInitiator
					switch mode {
					case "Make":
						object = newLifetimeInitiator()
						require.NoError(t, c.Make(object))
					case "Transient", "TransientLazy":
						require.NoError(t, c.Resolve(&object))
					case "NamedTransient", "NamedTransientLazy":
						require.NoError(t, c.NamedResolve(&object, "request"))
					}
					require.Equal(t, int32(1), object.calls.Load())
					objects[i] = weak.Make(object)
				}
				return objects
			}()

			collectUntil(t, func() bool {
				for _, object := range objects {
					if object.Value() != nil {
						return false
					}
				}
				return initializationCount(c) == registered
			})
			runtime.KeepAlive(c)
		})
	}
}

func TestContainerInitializesTheSameLiveObjectOnce(t *testing.T) {
	c := NewContainer()
	object := newLifetimeInitiator()
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if err := c.Make(object); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	runtime.GC()
	require.NoError(t, c.Make(object))
	require.Equal(t, int32(1), object.calls.Load())
	require.Equal(t, 1, initializationCount(c))
}

func TestContainerSharesInitializationAcrossBindings(t *testing.T) {
	c := NewContainer()
	object := newLifetimeInitiator()
	require.NoError(t, c.Singleton(func() *lifetimeInitiator { return object }))
	require.NoError(t, c.Singleton(func() core.Initiator { return object }))
	require.NoError(t, c.NamedSingleton("same", func() core.Initiator { return object }))
	var concrete *lifetimeInitiator
	var abstraction, named core.Initiator
	require.NoError(t, c.Resolve(&concrete))
	require.NoError(t, c.Resolve(&abstraction))
	require.NoError(t, c.NamedResolve(&named, "same"))
	require.NoError(t, c.Make(object))
	require.Same(t, object, concrete)
	require.Same(t, object, abstraction)
	require.Same(t, object, named)
	require.Equal(t, int32(1), object.calls.Load())
	require.Equal(t, 1, initializationCount(c))

	c.Reset()
	require.NoError(t, c.Make(object))
	require.Equal(t, int32(2), object.calls.Load(), "Reset permits initialization again")
}

type EmbeddedLifetimeInitiator struct{ calls atomic.Int32 }

func (s *EmbeddedLifetimeInitiator) Init() { s.calls.Add(1) }

type outerLifetimeInitiator struct {
	EmbeddedLifetimeInitiator
	calls atomic.Int32
}

func (s *outerLifetimeInitiator) Init() { s.calls.Add(1) }

func TestContainerDistinguishesEmbeddedInitializerAtTheSameAddress(t *testing.T) {
	c := NewContainer()
	object := &outerLifetimeInitiator{}
	require.NoError(t, c.Make(object))
	require.NoError(t, c.Make(object))
	require.Equal(t, int32(1), object.calls.Load())
	require.Equal(t, int32(1), object.EmbeddedLifetimeInitiator.calls.Load())
}

func TestInitializationCleanupDoesNotKeepContainerAlive(t *testing.T) {
	object := newLifetimeInitiator()
	container := func() weak.Pointer[Container] {
		c := NewContainer()
		require.NoError(t, c.Make(object))
		return weak.Make(c)
	}()
	collectUntil(t, func() bool { return container.Value() == nil })
	runtime.KeepAlive(object)
}

func TestDiscardedContainersReleaseRegistrationsOnLiveObjects(t *testing.T) {
	object := newLifetimeInitiator()
	containers := make([]weak.Pointer[Container], 32)
	registries := make([]weak.Pointer[initializationRegistry], len(containers))
	records := make([]weak.Pointer[initializationRecord], len(containers))
	func() {
		for i := range containers {
			c := NewContainer()
			require.NoError(t, c.Make(object))
			containers[i] = weak.Make(c)
			registries[i] = weak.Make(c.initializations)
			c.initializations.initMu.Lock()
			for _, record := range c.initializations.initOnceMap {
				records[i] = weak.Make(record)
			}
			c.initializations.initMu.Unlock()
		}
	}()
	collectUntil(t, func() bool {
		for i := range containers {
			if containers[i].Value() != nil || registries[i].Value() != nil || records[i].Value() != nil {
				return false
			}
		}
		return true
	})
	runtime.KeepAlive(object)
}

func TestInitializationCleanupPreservesApplicationFinalizer(t *testing.T) {
	c := NewContainer()
	finalized := make(chan struct{})
	func() {
		object := newLifetimeInitiator()
		runtime.SetFinalizer(object, func(*lifetimeInitiator) { close(finalized) })
		require.NoError(t, c.Make(object))
	}()
	collectUntil(t, func() bool {
		select {
		case <-finalized:
			return initializationCount(c) == 0
		default:
			return false
		}
	})
	runtime.KeepAlive(c)
}
