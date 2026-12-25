package command

import (
	"context"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/validator"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type flagLevel string

type flagTime struct{ hour string }

func (thiz *flagTime) UnmarshalText(text []byte) error {
	at, err := time.Parse("15:04", string(text))
	thiz.hour = at.Format("15h")
	return err
}

type flagsCommand struct {
	Text     string        `command:"flag,name=text,default=a=b,description=the name=value pair, if any"`
	Int      int           `command:"flag,name=int,default=-3"`
	Int8     int8          `command:"flag,name=int8"`
	Int16    int16         `command:"flag,name=int16"`
	Int32    int32         `command:"flag,name=int32,default=7"`
	Int64    int64         `command:"flag,name=int64,default=8"`
	Uint     uint          `command:"flag,name=uint"`
	Uint8    uint8         `command:"flag,name=uint8"`
	Uint32   uint32        `command:"flag,name=uint32,default=9"`
	Uint64   uint64        `command:"flag,name=uint64"`
	Float32  float32       `command:"flag,name=float32,default=1.5"`
	Float64  float64       `command:"flag,name=float64,default=2.5"`
	Bool     bool          `command:"flag, name=bool"`
	Duration time.Duration `command:"flag,name=duration,default=90s"`
	Level    flagLevel     `command:"flag,name=level,default=info"`
	At       flagTime      `command:"flag,name=at"`
	Unnamed  string        `command:"flag"`
	Spaced   string        `command:"flag name=spaced"`
	Colon    string        `command:"flag:name=colon,default=c"`
	Other    []string
}

func (*flagsCommand) GetName() string         { return "flags" }
func (*flagsCommand) Execute(context.Context) {}

type checkedCommand struct {
	Mail string `command:"flag,name=mail-to" json:"mail_to" validate:"omitempty,email"`
	Name string `command:"flag,name=name" validate:"required"`
}

func (*checkedCommand) GetName() string         { return "checked" }
func (*checkedCommand) Execute(context.Context) {}

type sliceCommand struct {
	Names []string `command:"flag,name=names"`
}

func (*sliceCommand) GetName() string         { return "slice" }
func (*sliceCommand) Execute(context.Context) {}

type badDefaultCommand struct {
	Count int16 `command:"flag,name=count,default=40000"`
}

func (*badDefaultCommand) GetName() string         { return "bad" }
func (*badDefaultCommand) Execute(context.Context) {}

type valueCommand struct {
	Name string `command:"flag,name=name"`
}

func (valueCommand) GetName() string         { return "value" }
func (valueCommand) Execute(context.Context) {}

func flagsResolver(t *testing.T, args ...string) Resolver {
	t.Helper()

	previousArgs, previousHandling := os.Args, flagErrorHandling
	os.Args = append([]string{"cli"}, args...)
	flagErrorHandling = flag.ContinueOnError
	t.Cleanup(func() { os.Args, flagErrorHandling = previousArgs, previousHandling })

	consoleContext := &ConsoleContext{}
	consoleContext.RegisterCommand(&flagsCommand{})
	consoleContext.RegisterCommand(&checkedCommand{})
	consoleContext.RegisterCommand(&sliceCommand{})
	consoleContext.RegisterCommand(&badDefaultCommand{})
	consoleContext.RegisterCommand(valueCommand{})
	return Resolver{consoleContext: consoleContext, validator: validator.New()}
}

// TestAFlagOfEveryBasicKind: only string, bool, int, int64, uint, uint64 and float64 worked. The
// others passed the switch and panicked in reflect, whether the flag was given or not.
func TestAFlagOfEveryBasicKind(t *testing.T) {
	assert.Equal(t, &flagsCommand{
		Text: "a=b", Int: -3, Int32: 7, Int64: 8, Uint32: 9, Float32: 1.5, Float64: 2.5,
		Duration: 90 * time.Second, Level: "info", Colon: "c",
	}, flagsResolver(t, "flags").ResolveCommand("flags"), "the defaults")

	assert.Equal(t, &flagsCommand{
		Text: "x=y", Int: 1, Int8: -128, Int16: 2, Int32: 3, Int64: 4, Uint: 5, Uint8: 255, Uint32: 6,
		Uint64: 7, Float32: 0.25, Float64: 0.5, Bool: true, Duration: time.Minute, Level: "debug",
		At: flagTime{"13h"}, Unnamed: "u", Spaced: "s", Colon: "d",
	}, flagsResolver(t, "flags", "-text=x=y", "-int=1", "-int8=-128", "-int16=2", "-int32=3", "-int64=4",
		"-uint=5", "-uint8=255", "-uint32=6", "-uint64=7", "-float32=0.25", "-float64=0.5", "-bool",
		"-duration=1m", "-level=debug", "-at=13:30", "-Unnamed=u", "-spaced=s", "-colon=d").ResolveCommand("flags"))
}

func TestAFlagThatDoesNotFitIsRefusedByName(t *testing.T) {
	for _, arg := range []string{"-int8=128", "-uint8=-1", "-uint8=256", "-float32=1e300", "-duration=5", "-at=noon"} {
		resolver := flagsResolver(t, "flags", arg)
		message := panicText(t, func() { resolver.ResolveCommand("flags") })
		assert.Contains(t, message, "invalid value")
		name, _, _ := strings.Cut(arg, "=")
		assert.Contains(t, message, name)
	}

	bad := flagsResolver(t, "bad")
	assert.Contains(t, panicText(t, func() { bad.ResolveCommand("bad") }), "count")

	slice := flagsResolver(t, "slice")
	message := panicText(t, func() { slice.ResolveCommand("slice") })
	assert.Contains(t, message, "Names")
	assert.Contains(t, message, "[]string")

	value := flagsResolver(t, "value", "-name=x")
	assert.Contains(t, panicText(t, func() { value.ResolveCommand("value") }), "pointer")
}

// TestAFlagThatBreaksItsRuleIsNamed: the resolver expected an error of go-playground's and panicked
// with a failed type assertion, so nobody learned which flag was wrong.
func TestAFlagThatBreaksItsRuleIsNamed(t *testing.T) {
	resolver := flagsResolver(t, "checked", "-mail-to=nobody")
	message := panicText(t, func() { resolver.ResolveCommand("checked") })
	assert.Contains(t, message, "-mail-to")
	assert.Contains(t, message, "-name")
	assert.NotContains(t, message, "interface conversion")

	require.NotPanics(t, func() { flagsResolver(t, "checked", "-name=x").ResolveCommand("checked") })
}

func panicText(t *testing.T, run func()) (text string) {
	t.Helper()
	defer func() {
		switch recovered := recover().(type) {
		case nil:
			t.Error("did not panic")
		case error:
			text = recovered.Error()
		case string:
			text = recovered
		}
	}()
	run()
	return ""
}
