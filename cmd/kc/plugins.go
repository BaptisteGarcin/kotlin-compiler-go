package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/check"
	"github.com/barteo/kotlin-compiler-go/internal/driver"
)

// The ids of kotlinc's plugins that take annotations, in -P.
const (
	allOpenPluginID     = "org.jetbrains.kotlin.allopen"
	noArgPluginID       = "org.jetbrains.kotlin.noarg"
	receiverPluginID    = "org.jetbrains.kotlin.samWithReceiver"
	powerAssertPluginID = "org.jetbrains.kotlin.powerassert"
	assignmentPluginID  = "org.jetbrains.kotlin.assignment"
	lombokPluginID      = "org.jetbrains.kotlin.lombok"
)

// pluginOptions are the compiler plugins' options, from -P. The all-open
// no-arg, sam-with-receiver and assignment plugins are on if they have
// annotations, and power-assert if it has functions.
type pluginOptions struct {
	metro                                    map[string]string
	allOpen, noArg                           []string // the annotations' qualified names
	noArgInit                                bool
	samWithReceiver, assignment, powerAssert []string
	lombokConfig                             string // the path of a lombok.config
}

// set reads v, options of kotlinc's -P: plugin:<id>:<key>=<value>, or
// several separated by commas.
func (o *pluginOptions) set(v string) error {
	for _, opt := range strings.Split(strings.ReplaceAll(v, ",plugin:", "\x00plugin:"), "\x00") {
		if err := o.option(opt); err != nil {
			return err
		}
	}
	return nil
}

func (o *pluginOptions) option(v string) error {
	rest, ok := strings.CutPrefix(v, "plugin:")
	id, kv, ok2 := strings.Cut(rest, ":")
	key, value, ok3 := strings.Cut(kv, "=")
	if ok && ok2 && ok3 {
		switch id {
		case driver.MetroPluginID:
			o.metro[key] = value
			return nil
		case allOpenPluginID:
			switch key {
			case "annotation":
				o.allOpen = addNames(o.allOpen, value)
				return nil
			case "preset":
				return addPreset(&o.allOpen, check.AllOpenPresets, id, value)
			}
			return fmt.Errorf("unsupported option %s of plugin %s: only annotation and preset", key, id)
		case noArgPluginID:
			switch key {
			case "annotation":
				o.noArg = addNames(o.noArg, value)
				return nil
			case "preset":
				return addPreset(&o.noArg, check.NoArgPresets, id, value)
			case "invokeInitializers":
				o.noArgInit = value == "true"
				return nil
			}
			return fmt.Errorf("unsupported option %s of plugin %s: only annotation, preset and invokeInitializers", key, id)
		case powerAssertPluginID:
			if key != "function" {
				return fmt.Errorf("unsupported option %s of plugin %s: only function", key, id)
			}
			o.powerAssert = addNames(o.powerAssert, value)
			return nil
		case lombokPluginID:
			if key != "config" {
				return fmt.Errorf("unsupported option %s of plugin %s: only config", key, id)
			}
			o.lombokConfig = value
			return nil
		case receiverPluginID, assignmentPluginID:
			if key != "annotation" {
				return fmt.Errorf("unsupported option %s of plugin %s: only annotation", key, id)
			}
			if id == receiverPluginID {
				o.samWithReceiver = addNames(o.samWithReceiver, value)
			} else {
				o.assignment = addNames(o.assignment, value)
			}
			return nil
		}
	}
	return fmt.Errorf("unsupported plugin option %s: only plugin:<id>:key=value of %s", v, strings.Join([]string{driver.MetroPluginID, allOpenPluginID, noArgPluginID, receiverPluginID, assignmentPluginID, powerAssertPluginID, lombokPluginID}, ", "))
}

func addPreset(names *[]string, presets map[string][]string, id, preset string) error {
	as, ok := presets[preset]
	if !ok {
		return fmt.Errorf("unsupported preset %s of plugin %s", preset, id)
	}
	*names = addNames(*names, as...)
	return nil
}

func addNames(names []string, more ...string) []string {
	for _, n := range more {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}
