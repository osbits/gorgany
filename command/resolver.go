package command

import (
	"encoding"
	"errors"
	"flag"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	err2 "github.com/osbits/gorgany/v2/err"
	"github.com/osbits/gorgany/v2/log"
	"github.com/osbits/gorgany/v2/model"
)

type FlagConfig struct { //`command:"flag,default=value,name=name"`
	Name         string
	DefaultValue string
	Type         string
	Description  string
	Value        any
}

type Flags map[string]*FlagConfig //[fieldName]FlagConfig

// flagErrorHandling is how a command's flag set treats a flag the command does not
// declare. ExitOnError prints the usage and exits 2, which is right for a console binary;
// the resolver's tests switch it to ContinueOnError so a rejected flag fails the test
// instead of ending the test binary.
var flagErrorHandling = flag.ExitOnError

type Resolver struct {
	consoleContext core.IConsoleContext `container:"inject"`
	validator      core.IValidator      `container:"inject"`
}

func (thiz Resolver) ResolveCommand(commandName string) core.ICommand {
	command := thiz.consoleContext.GetCommand(commandName)
	if command == nil {
		log.Log("").Panicf("Command %s does not exist", commandName)
	}
	rvCommand := reflect.ValueOf(command)
	if rvCommand.Kind() == reflect.Pointer {
		rvCommand = rvCommand.Elem()
	}

	commandFlags := flag.NewFlagSet(commandName, flagErrorHandling)

	flags := thiz.parseDefinedFlags(rvCommand.Type())
	thiz.parseInputFlags(rvCommand, flags, commandFlags)

	err := thiz.validator.ValidateStruct(command)
	if err != nil {
		commandFlags.PrintDefaults()

		var broken *err2.ValidationErrors
		if !errors.As(err, &broken) {
			log.Log("").Panicf("Command %s cannot be validated: %v", commandName, err)
		}

		log.Log("").Panicf("Invalid argument: %s", strings.Join(describe(*broken, rvCommand.Type(), flags), "; "))
	}

	return command
}

// describe says which flag each error is about. An error has the wire name of its field.
func describe(broken err2.ValidationErrors, rtCommand reflect.Type, flags Flags) []string {
	flagNames := make(map[string]string, len(flags))
	for fieldName, flagConfig := range flags {
		if field, ok := rtCommand.FieldByName(fieldName); ok {
			flagNames[model.WireFieldName(field)] = "flag -" + flagConfig.Name + ": "
		}
	}
	messages := make([]string, 0, len(broken))
	for _, one := range broken {
		messages = append(messages, flagNames[one.Field]+one.Error())
	}
	return messages
}

func (thiz Resolver) parseDefinedFlags(rtCommand reflect.Type) Flags {
	flags := make(Flags)
	for i := 0; i < rtCommand.NumField(); i++ {
		field := rtCommand.Field(i)
		vals, ok := field.Tag.Lookup("command")
		if !ok || !strings.Contains(vals, "flag") {
			continue
		}

		flagConfig := FlagConfig{Type: field.Type.Name()}
		for i, val := range strings.Split(vals, ",") {
			key, value, _ := strings.Cut(val, "=")
			if value == "" {
				continue
			}
			if i == 0 { // `flag name=value` has always been read as well
				key = strings.TrimPrefix(strings.TrimLeft(key, " "), "flag")
				key = strings.TrimLeft(key, " :;")
			}
			switch strings.TrimSpace(key) {
			case "name":
				flagConfig.Name = strings.TrimSpace(value)
			case "default":
				flagConfig.DefaultValue = value
			case "description":
				flagConfig.Description = value
			}
		}
		if flagConfig.Name == "" {
			flagConfig.Name = field.Name
		}

		flags[field.Name] = &flagConfig
	}

	return flags
}

// parseInputFlags declares flags on commandFlags, sets the fields of the command they belong to to
// their defaults, and then to what the command line says.
func (thiz Resolver) parseInputFlags(rvCommand reflect.Value, flags Flags, commandFlags *flag.FlagSet) {
	for fieldName, flagConfig := range flags {
		field := rvCommand.FieldByName(fieldName)
		if !field.CanSet() {
			log.Log("").Panicf("%s.%s cannot hold the flag -%s: the field has to be exported and the "+
				"command registered as a pointer", rvCommand.Type(), fieldName, flagConfig.Name)
		}
		field.SetZero()
		if !(flagValue{field}).supported() {
			log.Log("").Panicf("%s.%s cannot hold the flag -%s: a %s is not a type a flag can have",
				rvCommand.Type(), fieldName, flagConfig.Name, field.Type())
		}
		if flagConfig.DefaultValue != "" {
			if err := (flagValue{field}).parse(flagConfig.DefaultValue, 10); err != nil {
				log.Log("").Panicf("the default %q of the flag -%s does not fit %s.%s: %v",
					flagConfig.DefaultValue, flagConfig.Name, rvCommand.Type(), fieldName, err)
			}
		}

		// The flag package describes its own types better in the usage it prints.
		switch target := field.Addr().Interface().(type) {
		case *string:
			commandFlags.StringVar(target, flagConfig.Name, *target, flagConfig.Description)
		case *int:
			commandFlags.IntVar(target, flagConfig.Name, *target, flagConfig.Description)
		case *int64:
			commandFlags.Int64Var(target, flagConfig.Name, *target, flagConfig.Description)
		case *uint:
			commandFlags.UintVar(target, flagConfig.Name, *target, flagConfig.Description)
		case *uint64:
			commandFlags.Uint64Var(target, flagConfig.Name, *target, flagConfig.Description)
		case *float64:
			commandFlags.Float64Var(target, flagConfig.Name, *target, flagConfig.Description)
		case *bool:
			commandFlags.BoolVar(target, flagConfig.Name, *target, flagConfig.Description)
		case *time.Duration:
			commandFlags.DurationVar(target, flagConfig.Name, *target, flagConfig.Description)
		default:
			commandFlags.Var(flagValue{field}, flagConfig.Name, flagConfig.Description)
		}
		flagConfig.Value = field.Addr().Interface()
	}

	if err := commandFlags.Parse(os.Args[2:]); err != nil {
		panic(err)
	}
}

// flagValue is a field of a command as a flag.Value.
type flagValue struct{ field reflect.Value }

func (thiz flagValue) supported() bool {
	if _, ok := thiz.field.Addr().Interface().(encoding.TextUnmarshaler); ok {
		return true
	}
	switch thiz.field.Kind() {
	case reflect.String, reflect.Bool, reflect.Float32, reflect.Float64,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	}
	return false
}

// String is also called on the zero flagValue, by the flag package.
func (thiz flagValue) String() string {
	if !thiz.field.IsValid() || thiz.field.IsZero() {
		return ""
	}
	return fmt.Sprint(thiz.field.Interface())
}

func (thiz flagValue) IsBoolFlag() bool {
	return thiz.field.IsValid() && thiz.field.Kind() == reflect.Bool
}

// Set reads a number as the flag package does, which knows 0x10 and 010.
func (thiz flagValue) Set(text string) error { return thiz.parse(text, 0) }

func (thiz flagValue) parse(text string, base int) error {
	target := thiz.field.Addr().Interface()
	if duration, ok := target.(*time.Duration); ok {
		value, err := time.ParseDuration(text)
		*duration = value
		return err
	}
	if unmarshaler, ok := target.(encoding.TextUnmarshaler); ok {
		return unmarshaler.UnmarshalText([]byte(text))
	}

	switch thiz.field.Kind() {
	case reflect.String:
		thiz.field.SetString(text)
	case reflect.Bool:
		value, err := strconv.ParseBool(text)
		if err != nil {
			return err
		}
		thiz.field.SetBool(value)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		value, err := strconv.ParseInt(text, base, thiz.field.Type().Bits())
		if err != nil {
			return err
		}
		thiz.field.SetInt(value)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		value, err := strconv.ParseUint(text, base, thiz.field.Type().Bits())
		if err != nil {
			return err
		}
		thiz.field.SetUint(value)
	case reflect.Float32, reflect.Float64:
		value, err := strconv.ParseFloat(text, thiz.field.Type().Bits())
		if err != nil {
			return err
		}
		thiz.field.SetFloat(value)
	}
	return nil
}
