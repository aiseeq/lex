package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/aiseeq/akit/v2/edit"
	"github.com/aiseeq/lex/internal/lex"
)

const itemUsage = `usage: lex item add --codex DIR (--after ITEM | --before ITEM) [--goal T] [--basis T] [--drop-when T] [--kind T] [--] TEXT FILE
       lex item del --codex DIR [--] ITEM FILE
       lex item move --codex DIR (--after ITEM | --before ITEM) [--] ITEM FILE
       lex item set --codex DIR [--goal T] [--basis T] [--drop-when T] [--kind T] [--] ITEM FILE`

// itemFieldFlags are the flags of the fragment header fields.
var itemFieldFlags = map[string]string{"--goal": "цель", "--basis": "основание", "--drop-when": "снять_когда", "--kind": "вид"}

type itemOptions struct {
	codex, file string
	change      lex.ItemChange
	positional  []string
}

// parseItemArguments reads flags anywhere before "--"; as in lex sub, "- list item" is a text and not a flag.
func parseItemArguments(args []string) (itemOptions, bool, error) {
	var opts itemOptions
	if len(args) == 0 {
		return opts, false, usage(itemUsage)
	}
	if args[0] == "-h" || args[0] == "--help" {
		return opts, true, nil
	}
	opts.change.Action = lex.ItemAction(args[0])
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			opts.positional = append(opts.positional, args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			return opts, true, nil
		}
		if !edit.LooksLikeSubFlag(arg) {
			opts.positional = append(opts.positional, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		if !hasValue {
			i++
			if i >= len(args) {
				return opts, false, usage(name + " requires a value\n" + itemUsage)
			}
			value = args[i]
		}
		if err := opts.setFlag(name, value); err != nil {
			return opts, false, err
		}
	}
	return opts, false, opts.finish()
}

func (opts *itemOptions) setFlag(name, value string) error {
	if field := itemFieldFlags[name]; field != "" {
		opts.change.Fields = append(opts.change.Fields, lex.ItemField{Name: field, Value: value})
		return nil
	}
	switch name {
	case "--codex":
		opts.codex = value
	case "--after", "--before":
		if opts.change.Anchor != "" {
			return usage("give one place: --after or --before\n" + itemUsage)
		}
		if value == "" {
			return usage(name + " requires a value\n" + itemUsage)
		}
		opts.change.Anchor, opts.change.Before = value, name == "--before"
	default:
		return usage(fmt.Sprintf("unknown flag %s (use -- before a text that starts with -)\n%s", name, itemUsage))
	}
	return nil
}

// finish checks that the action has all its arguments and no others.
func (opts *itemOptions) finish() error {
	change := &opts.change
	var place, fields, needFields bool
	switch change.Action {
	case lex.ItemAdd:
		place, fields = true, true
	case lex.ItemDelete:
	case lex.ItemMove:
		place = true
	case lex.ItemSet:
		fields, needFields = true, true
	default:
		return usage(fmt.Sprintf("unknown action %q\n%s", change.Action, itemUsage))
	}
	if opts.codex == "" {
		return usage("--codex DIR is required\n" + itemUsage)
	}
	if place != (change.Anchor != "") || !fields && len(change.Fields) > 0 || needFields && len(change.Fields) == 0 || len(opts.positional) != 2 {
		return usage(itemUsage)
	}
	opts.file = opts.positional[1]
	if change.Action == lex.ItemAdd {
		change.Text = opts.positional[0]
	} else if change.Item = opts.positional[0]; change.Item == "" {
		return usage("ITEM is empty\n" + itemUsage)
	}
	return nil
}

func itemCommand(args []string) error {
	opts, help, err := parseItemArguments(args)
	if help {
		command, _ := findCommand("item")
		fmt.Print(commandUsageText(command))
		return nil
	}
	if err != nil {
		return err
	}
	result, err := lex.Item(opts.codex, opts.file, opts.change)
	if err != nil {
		return err
	}
	if len(result.Changed) == 0 {
		fmt.Println("lex item: nothing changed: " + opts.file + " and its fragments are so already")
	} else {
		if opts.change.Action == lex.ItemAdd {
			fmt.Println("added " + result.ID)
		}
		for _, path := range result.Shared {
			fmt.Println("shared fragment: also rebuilt " + path)
		}
		printCodexChangeHint(opts.codex, result.Changed)
		printProjectRepositoryChanges(append([]string{opts.file}, result.Shared...))
	}
	for _, warning := range result.Warnings {
		fmt.Fprintln(os.Stderr, "warning: "+warning)
	}
	if len(result.Empty) > 0 {
		fmt.Fprintln(os.Stderr, "give the rule its fields: "+itemSetCommand(opts, result))
	}
	return nil
}

// itemSetCommand is the command that fills the empty fields of the item.
func itemSetCommand(opts itemOptions, result lex.ItemResult) string {
	words := []string{"lex item set --codex", shellWord(opts.codex)}
	for _, flag := range []string{"--goal", "--basis"} {
		for _, field := range result.Empty {
			if itemFieldFlags[flag] == field {
				words = append(words, flag, "'…'")
			}
		}
	}
	return strings.Join(append(words, shellWord(result.ID), shellWord(opts.file)), " ")
}
