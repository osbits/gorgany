package service

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

type concurrentSingletonDependency struct{ value int }

type concurrentSingletonService struct {
	Dependency  *concurrentSingletonDependency `container:"inject"`
	initialized bool
	initialize  func()
}

func (s *concurrentSingletonService) Init() {
	if s.initialize != nil {
		s.initialize()
	}
	s.initialized = true
}

type singletonResolution struct {
	instance *concurrentSingletonService
	err      error
	panicked interface{}
}

func resolveConcurrentSingleton(c *Container) (result singletonResolution) {
	defer func() { result.panicked = recover() }()
	result.err = c.Resolve(&result.instance)
	return result
}

func receiveSingletonResolution(t *testing.T, results <-chan singletonResolution) singletonResolution {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("singleton resolution remained blocked")
		return singletonResolution{}
	}
}

func TestContainerSingletonWaitsForInjectionAndInit(t *testing.T) {
	for _, phase := range []string{"injection", "Init"} {
		t.Run(phase, func(t *testing.T) {
			c := NewContainer()
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(unblock)
			block := func() { close(entered); <-release }
			require.NoError(t, c.SingletonLazy(func() *concurrentSingletonDependency {
				if phase == "injection" {
					block()
				}
				return &concurrentSingletonDependency{value: 42}
			}))
			require.NoError(t, c.SingletonLazy(func() *concurrentSingletonService {
				s := &concurrentSingletonService{}
				if phase == "Init" {
					s.initialize = block
				}
				return s
			}))
			first := make(chan singletonResolution, 1)
			go func() { first <- resolveConcurrentSingleton(c) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("singleton construction did not start")
			}
			second := make(chan singletonResolution, 1)
			started := make(chan struct{})
			go func() { close(started); second <- resolveConcurrentSingleton(c) }()
			<-started
			var early *singletonResolution
			select {
			case result := <-second:
				early = &result
				t.Error("Resolve returned before field injection and Init completed")
			case <-time.After(50 * time.Millisecond):
			}
			unblock()
			one := receiveSingletonResolution(t, first)
			two := singletonResolution{}
			if early != nil {
				two = *early
			} else {
				two = receiveSingletonResolution(t, second)
			}
			for _, result := range []singletonResolution{one, two} {
				require.NoError(t, result.err)
				require.Nil(t, result.panicked)
				require.True(t, result.instance.initialized)
				require.Equal(t, 42, result.instance.Dependency.value)
			}
			require.Same(t, one.instance, two.instance)
		})
	}
}

func TestContainerConcurrentSingletonFirstResolution(t *testing.T) {
	c := NewContainer()
	var calls atomic.Int32
	require.NoError(t, c.SingletonLazy(func() *concurrentSingletonDependency {
		return &concurrentSingletonDependency{value: 42}
	}))
	require.NoError(t, c.SingletonLazy(func() *concurrentSingletonService {
		calls.Add(1)
		return &concurrentSingletonService{}
	}))
	start := make(chan struct{})
	results := make(chan singletonResolution, 32)
	for range cap(results) {
		go func() {
			<-start
			result := resolveConcurrentSingleton(c)
			if result.err == nil && result.panicked == nil {
				// Read ordinary fields immediately after Resolve; the race detector
				// verifies publication synchronizes with both construction and Init.
				if !result.instance.initialized || result.instance.Dependency.value != 42 {
					result.err = errors.New("singleton was incompletely initialized")
				}
			}
			results <- result
		}()
	}
	close(start)
	var first *concurrentSingletonService
	for range cap(results) {
		result := receiveSingletonResolution(t, results)
		require.NoError(t, result.err)
		require.Nil(t, result.panicked)
		if first == nil {
			first = result.instance
		}
		require.Same(t, first, result.instance)
	}
	require.Equal(t, int32(1), calls.Load())
}

func TestContainerSingletonFailureReleasesWaiters(t *testing.T) {
	for _, failure := range []string{"resolver error", "resolver panic", "injection error", "Init panic"} {
		t.Run(failure, func(t *testing.T) {
			c := NewContainer()
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(unblock)
			block := func() { close(entered); <-release }
			failed := errors.New("construction failed")
			var attempts, dependencyAttempts atomic.Int32
			require.NoError(t, c.SingletonLazy(func() (*concurrentSingletonDependency, error) {
				if dependencyAttempts.Add(1) == 1 && failure == "injection error" {
					block()
					return nil, failed
				}
				return &concurrentSingletonDependency{value: 42}, nil
			}))
			require.NoError(t, c.SingletonLazy(func() (*concurrentSingletonService, error) {
				s := &concurrentSingletonService{}
				if attempts.Add(1) == 1 {
					switch failure {
					case "resolver error":
						block()
						return nil, failed
					case "resolver panic":
						block()
						panic(failed)
					case "Init panic":
						s.initialize = func() { block(); panic(failed) }
					}
				}
				return s, nil
			}))
			first := make(chan singletonResolution, 1)
			go func() { first <- resolveConcurrentSingleton(c) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("singleton construction did not start")
			}
			waiters := make(chan singletonResolution, 8)
			var started sync.WaitGroup
			started.Add(cap(waiters))
			for range cap(waiters) {
				go func() {
					started.Done()
					waiters <- resolveConcurrentSingleton(c)
				}()
			}
			started.Wait()
			unblock()
			one := receiveSingletonResolution(t, first)
			if failure == "resolver panic" || failure == "Init panic" {
				require.Equal(t, failed, one.panicked)
			} else {
				require.ErrorIs(t, one.err, failed)
			}
			var recovered *concurrentSingletonService
			for range cap(waiters) {
				result := receiveSingletonResolution(t, waiters)
				require.NoError(t, result.err)
				require.Nil(t, result.panicked)
				require.True(t, result.instance.initialized)
				require.Equal(t, 42, result.instance.Dependency.value)
				if recovered == nil {
					recovered = result.instance
				}
				require.Same(t, recovered, result.instance)
			}
			require.Equal(t, int32(2), attempts.Load())
		})
	}
}

type circularSingletonInterface interface {
	self() circularSingletonInterface
}

type circularSingletonAlias struct {
	Self circularSingletonInterface `container:"inject"`
}

func (s *circularSingletonAlias) self() circularSingletonInterface { return s.Self }

func TestContainerSingletonCircularAliasUsesOwningResolution(t *testing.T) {
	viper.Set("app.ioc.circularDependenciesMode", "skip")
	t.Cleanup(func() { viper.Set("app.ioc.circularDependenciesMode", "") })
	c := NewContainer()
	require.NoError(t, c.SingletonLazy(func() *circularSingletonAlias { return &circularSingletonAlias{} }))
	var instance *circularSingletonAlias
	require.NoError(t, c.Resolve(&instance))
	require.Same(t, instance, instance.Self)
}

type concurrentCircularA struct {
	B           *concurrentCircularB `container:"inject"`
	initialized bool
}

func (s *concurrentCircularA) Init() { s.initialized = true }

type concurrentCircularB struct {
	A           *concurrentCircularA `container:"inject"`
	initialized bool
}

func (s *concurrentCircularB) Init() { s.initialized = true }

func TestContainerConcurrentCircularSingletonsDoNotDeadlock(t *testing.T) {
	viper.Set("app.ioc.circularDependenciesMode", "skip")
	t.Cleanup(func() { viper.Set("app.ioc.circularDependenciesMode", "") })
	c := NewContainer()
	aEntered, bEntered, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var aStarted, bStarted, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	require.NoError(t, c.SingletonLazy(func() *concurrentCircularA {
		aStarted.Do(func() { close(aEntered) })
		<-release
		return &concurrentCircularA{}
	}))
	require.NoError(t, c.SingletonLazy(func() *concurrentCircularB {
		bStarted.Do(func() { close(bEntered) })
		<-release
		return &concurrentCircularB{}
	}))
	results := make(chan error, 2)
	go func() {
		var a *concurrentCircularA
		err := c.Resolve(&a)
		if err == nil && (!a.initialized || a.B == nil || !a.B.initialized || a.B.A != a) {
			err = errors.New("received an unfinished circular singleton")
		}
		results <- err
	}()
	go func() {
		var b *concurrentCircularB
		err := c.Resolve(&b)
		if err == nil && (!b.initialized || b.A == nil || !b.A.initialized || b.A.B != b) {
			err = errors.New("received an unfinished circular singleton")
		}
		results <- err
	}()
	for _, entered := range []<-chan struct{}{aEntered, bEntered} {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent singleton constructor did not start")
		}
	}
	// Both resolutions now own one binding, so neither can satisfy its field
	// dependency until the other construction yields or reports a cycle.
	unblock()
	failures := 0
	for range 2 {
		select {
		case err := <-results:
			if err != nil {
				failures++
				require.ErrorContains(t, err, "concurrent singleton dependency cycle")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent circular singleton resolutions deadlocked")
		}
	}
	require.Equal(t, 1, failures)
	var a *concurrentCircularA
	var b *concurrentCircularB
	require.NoError(t, c.Resolve(&a))
	require.NoError(t, c.Resolve(&b))
	require.Same(t, b, a.B)
	require.Same(t, a, b.A)
}
