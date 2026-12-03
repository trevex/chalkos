// Command docgen writes the pages of chalkos's documentation that are generated from its command
// line tools and config schemas, and checks the commands, config documents and Nix files its pages
// show.
//
//	docgen cli DIR ZENSICAL_TOML DOCS_DIR
//
// writes a page per command of chalkctl, chalklab, chalkbuild and chalkcfg to DIR and their
// navigation to the region of ZENSICAL_TOML between the lines "# BEGIN docgen cli" and
// "# END docgen cli". A link of the help to the site links the page of DOCS_DIR it names, titled
// by the page's title or the heading its anchor names.
//
//	docgen kinds PAGE SCHEMAS_DIR [SCHEMA_FILE...]
//
// writes the page of config kinds to PAGE from the JSON Schemas in SCHEMAS_DIR, an image's schemas
// directory, and the schema files given, those of chalkctl's and chalklab's own files.
//
//	docgen options DIR TEMPLATES_DIR ARGUMENTS_JSON OPTIONS_JSON
//
// writes the pages of mkImages's arguments, of the image options and of the extension API to DIR,
// from nixosOptionsDoc's optionsJSON of the arguments at ARGUMENTS_JSON and of the node modules'
// options at OPTIONS_JSON. Each page opens with TEMPLATES_DIR/<page>.head.md and may end with
// <page>.tail.md before its sources. An option that no section of the pages holds fails it.
//
//	docgen builtins PAGE DEFAULT_IMAGE PLAIN_IMAGE ROUTER_IMAGE
//
// writes the page of built-in change rules, facts, outputs, effects and diagnostics to PAGE from
// three images' system.build.chalkosRulesImage: DEFAULT_IMAGE, of an image with the Kubernetes
// flavor, PLAIN_IMAGE, of an image without a flavor, and ROUTER_IMAGE, of a router image. Those of
// PLAIN_IMAGE are every image's, the others those of images with Kubernetes or of router images.
//
//	docgen check DOCS_DIR
//
// fails when a shell code block of the Markdown files under DOCS_DIR, but not under
// DOCS_DIR/superpowers, runs a chalkctl, chalklab, chalkbuild or chalkcfg command or passes a flag
// they do not have.
//
//	docgen yaml DOCS_DIR SCHEMAS_DIR
//
// fails when a YAML block of those files holds a config document of a chalkos group, or of a group
// the schemas declare, that the schemas in SCHEMAS_DIR refuse.
//
//	docgen nix DOCS_DIR OUT_DIR
//
// writes the Nix blocks of those files that are whole files, titled with a .nix file name, to
// OUT_DIR, for a Nix parser to check.
//
//	docgen packages PAGE ROOT
//
// fails when a directory of Go code below ROOT/cmd or ROOT/pkg has no row in the tables of the
// page PAGE, the contributors' list of programs and packages.
//
//	docgen cards OUT_DIR DOCS_DIR PAGE...
//
// writes the index pages PAGE, paths below DOCS_DIR, below OUT_DIR, each region of cards filled
// with a card per page its opening line <!-- docgen cards: PAGE... --> names: the page's title and
// description from its front matter. A page is read below OUT_DIR when it is there. An index page
// with a grid of cards outside such a region fails.
//
//	docgen abbr GLOSSARY OUT
//
// writes the terms of the glossary page GLOSSARY to OUT as Markdown abbreviations, which the site
// appends to every page, so a term shows its definition when the pointer rests on it.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/trevex/chalkos/pkg/chalkbuild"
	"github.com/trevex/chalkos/pkg/chalkcfg"
	"github.com/trevex/chalkos/pkg/chalkctl"
	chalkctlflavors "github.com/trevex/chalkos/pkg/chalkctl/flavors"
	"github.com/trevex/chalkos/pkg/chalklab"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "docgen:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 4 && args[0] == "cli":
		return writeCLI(programs(), args[1], args[2], args[3])
	case len(args) >= 3 && args[0] == "kinds":
		return writeKinds(args[1], args[2], args[3:])
	case len(args) == 5 && args[0] == "options":
		return writeOptions(args[1], args[2], args[3], args[4])
	case len(args) == 5 && args[0] == "builtins":
		return writeBuiltins(args[1], args[2], args[3], args[4])
	case len(args) == 2 && args[0] == "check":
		return check(programs, args[1])
	case len(args) == 3 && args[0] == "yaml":
		return checkYAML(args[1], args[2])
	case len(args) == 3 && args[0] == "nix":
		return writeNix(args[1], args[2])
	case len(args) == 3 && args[0] == "packages":
		return checkPackages(args[1], args[2])
	case len(args) == 3 && args[0] == "abbr":
		return writeAbbr(args[1], args[2])
	case len(args) >= 3 && args[0] == "cards":
		return writeCards(args[1], args[2], args[3:])
	}
	return errors.New("usage: docgen cli DIR ZENSICAL_TOML DOCS_DIR | docgen kinds PAGE SCHEMAS_DIR [SCHEMA_FILE...] | docgen options DIR TEMPLATES_DIR ARGUMENTS_JSON OPTIONS_JSON | docgen builtins PAGE DEFAULT_IMAGE PLAIN_IMAGE ROUTER_IMAGE | docgen check DOCS_DIR | docgen yaml DOCS_DIR SCHEMAS_DIR | docgen nix DOCS_DIR OUT_DIR | docgen packages PAGE ROOT | docgen abbr GLOSSARY OUT | docgen cards OUT_DIR DOCS_DIR PAGE...")
}

// programs are the four command trees with cobra's help and completion commands. The completion
// command gets docgen's description, since cobra creates it bound to the running program's output.
// chalkcfg has none, as nodes have no logins.
func programs() []*cobra.Command {
	roots := []*cobra.Command{chalkctl.New(chalkctl.Options{Flavors: chalkctlflavors.Builtin()}), chalklab.NewCommand(), chalkbuild.NewCommand(), chalkcfg.NewCommand()}
	for _, root := range roots {
		root.InitDefaultHelpCmd()
		if root.CompletionOptions.DisableDefaultCmd {
			continue
		}
		root.InitDefaultCompletionCmd()
		completion, _, _ := root.Find([]string{"completion"})
		completion.Short = completionShort
		completion.Long = fmt.Sprintf(completionLong, root.Name())
		completion.Example = fmt.Sprintf(completionExample, root.Name())
		for _, shell := range completion.Commands() {
			if f := shell.Flags().Lookup("no-descriptions"); f != nil {
				f.Usage = noDescriptionsUsage
			}
		}
	}
	return roots
}

// The description and example of a program's completion command, by the program's name, and the
// help of its shells' --no-descriptions.
const (
	completionShort = "Write a shell completion script"
	completionLong  = `Writes a script that completes %[1]s's commands and flags in bash, fish, PowerShell or zsh.
The table of shells says how to load it into the current session and into every new one. The
command needs no secrets file or client file.`
	completionExample = `  # Complete %[1]s's commands in every new bash session.
  %[1]s completion bash > ~/.local/share/bash-completion/completions/%[1]s`
	noDescriptionsUsage = "complete commands and flags without their descriptions"
)
