package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/proxy"
	"github.com/synmux/ur/internal/text"
)

const unknownLocation = "unknown"

type proxiesOutput struct {
	Proxies []proxyOutput `json:"proxies"`
}

// proxyOutput is a proxy as JSON. The URLs are secrets, so only the commands
// that are asked for them fill them in.
type proxyOutput struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// These two are left out when nobody knows, as for most proxies made without ur.
	Location        string `json:"location,omitempty"`
	ResidentialOnly *bool  `json:"residential_only,omitempty"`
	// URnetwork doesn't say this when it has just made the proxy.
	Created  time.Time `json:"created,omitzero"`
	HTTPURL  string    `json:"http_url,omitempty"`
	SOCKSURL string    `json:"socks_url,omitempty"`
}

func (app *App) proxyCommand() *cobra.Command {
	command := &cobra.Command{
		Use:     "proxy",
		Aliases: []string{"proxies"},
		Short:   "Make, list and remove your hosted proxies",
		Long: "Make, list and remove your hosted proxies. They run on URnetwork's computers, " +
			"so they keep working when yours is off, and any device can use them.\n\n" +
			"Hosted proxies need URnetwork's Pro plan. `ur mux` runs a proxy on this computer instead, and works with every plan.",
		Args: onlyCommands,
		RunE: func(command *cobra.Command, _ []string) error { return command.Help() },
	}
	command.AddCommand(
		app.proxyCreateCommand(), app.proxyListCommand(), app.proxyURLCommand(), app.proxyRemoveCommand(),
	)
	return command
}

func (app *App) proxyCreateCommand() *cobra.Command {
	var name string
	var residentialOnly, asJSON bool
	command := &cobra.Command{
		Use:     "create [location]",
		Aliases: []string{"new", "add"},
		Short:   "Make a proxy and print its URLs",
		Long: "Make a proxy in a country, region or city, and print its URLs. " +
			"That needs URnetwork's Pro plan. `ur mux` runs a proxy on this computer instead, and works with every plan.\n\n" +
			"Leave the location out to pick a country from a list, or use `best` to let URnetwork choose. " +
			"Anyone who has a proxy's URL can use the proxy, so treat it like a password.\n\n" +
			"With --residential, the proxy only ever comes out through home broadband and mobile connections. " +
			"That can't be changed later. If the location has no such connection, no proxy is made. " +
			"If it runs out of them later, the proxy stops working until there is one again.\n\n" +
			"URnetwork retires a proxy that nobody uses for 30 days.",
		Example: "ur proxy create germany\nur proxy create new york --name work\nur proxy create \"atlanta, georgia\"\n" +
			"ur proxy create best\nur proxy create japan --residential",
		RunE: func(command *cobra.Command, arguments []string) error {
			name = strings.TrimSpace(name)
			if command.Flags().Changed("name") {
				if err := checkName(name); err != nil {
					return err
				}
			}
			return app.createProxy(command.Context(), strings.Join(arguments, " "), name, residentialOnly, asJSON)
		},
	}
	command.Flags().StringVarP(&name, "name", "n", "", "What to call the proxy (default: its location)")
	command.Flags().BoolVar(&residentialOnly, "residential", false, "Only use home and mobile connections")
	addJSONFlag(command, &asJSON)
	command.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		var unknown *pflag.NotExistError
		if errors.As(err, &unknown) && slices.Contains([]string{locationFlag, locationsFlag, "l"}, unknown.GetSpecifiedName()) {
			return errors.New("give the place by itself, such as `ur proxy create germany`")
		}
		return command.Parent().FlagErrorFunc()(command, err)
	})
	return command
}

func checkName(name string) error {
	switch {
	case name == "":
		return errors.New("the name is empty")
	case text.Printable(name) != name:
		return errors.New("the name has characters in it that can't be shown")
	case utf8.RuneCountInString(name) > api.MaximumProxyNameLength:
		return fmt.Errorf("the name is longer than %d characters", api.MaximumProxyNameLength)
	}
	return nil
}

func (app *App) createProxy(ctx context.Context, query, name string, residentialOnly, asJSON bool) error {
	client, existing, needsPro, err := app.listProxies(ctx)
	switch {
	case err != nil:
		return err
	case needsPro: // before anybody picks a place for nothing
		return errNeedsPro
	}
	if name != "" && proxy.IsNameTaken(name, existing) {
		return fmt.Errorf("you already have a proxy called %q. Choose another name", name)
	}
	var place *api.Location
	if strings.TrimSpace(query) == "" {
		place, err = app.pickCountry(ctx, client)
	} else {
		place, err = app.findLocation(ctx, client, query)
	}
	if err != nil {
		return err
	}
	name = cmp.Or(name, proxy.DefaultName(place, existing))

	record, err := client.CreateProxy(ctx, api.NewProxy{
		Name:            name,
		Note:            proxy.NoteFor(place, residentialOnly),
		Location:        place,
		ResidentialOnly: residentialOnly,
	})
	if err != nil {
		return failedChange(err, fmt.Sprintf("create %q", name), fmt.Sprintf("the proxy %q was created", name), listOfProxies)
	}
	created, err := proxy.FromRecord(record)
	if err != nil {
		return fmt.Errorf("the proxy %q was created, but ur %w", name, err)
	}
	app.note("Created %q. Location: %s.", created.Name, describeExits(placeLabel(place), residentialOnly))
	return app.showURLs(created, asJSON)
}

func (app *App) proxyListCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your proxies",
		Long: "List your proxies, the oldest first.\n\n" +
			"URnetwork doesn't say where a proxy is, so ur keeps a record of it. " +
			"A proxy that was made without ur is shown as unknown, unless it has an exit of its own. " +
			"The same goes for whether it is residential only.",
		Args: noArguments,
		RunE: func(command *cobra.Command, _ []string) error {
			return app.showProxies(command.Context(), asJSON)
		},
	}
	addJSONFlag(command, &asJSON)
	return command
}

func (app *App) showProxies(ctx context.Context, asJSON bool) error {
	_, proxies, needsPro, err := app.listProxies(ctx)
	if err != nil {
		return err
	}
	if len(proxies) > 0 {
		app.noteNeedsPro(needsPro)
	}
	if asJSON {
		converted := make([]proxyOutput, 0, len(proxies))
		for _, listed := range proxies {
			converted = append(converted, newProxyOutput(listed))
		}
		return writeJSON(app.Stdout, proxiesOutput{Proxies: converted})
	}
	if len(proxies) == 0 {
		app.note("%s", sentence(sayNoProxies(needsPro)))
		return nil
	}
	// An ID is long and rarely useful, so it is shown only when names alone
	// can't tell the proxies apart.
	needIDs := !haveUniqueNames(proxies)
	headings := []string{"NAME", "LOCATION", "CREATED"}
	if needIDs {
		headings = append(headings, "ID")
	}
	rows := make([][]string, 0, len(proxies))
	for _, listed := range proxies {
		exits := describeExits(cmp.Or(listed.Location, unknownLocation), listed.ResidentialOnly)
		row := []string{cmp.Or(listed.Name, "-"), exits, formatDate(listed.Created)}
		if needIDs {
			row = append(row, text.Printable(listed.ID))
		}
		rows = append(rows, row)
	}
	return writeTable(app.Stdout, headings, rows)
}

// sayNoProxies says that there is no proxy yet, and what to do about it.
func sayNoProxies(needsPro bool) string {
	if needsPro {
		return "you have no proxies. " + sentence(errNeedsPro.Error())
	}
	return "you have no proxies. Make one with `ur proxy create`"
}

// noteNeedsPro says why proxies that are still there don't work.
func (app *App) noteNeedsPro(needsPro bool) {
	if needsPro {
		app.note("Your proxies don't work now, because hosted proxies need URnetwork's Pro plan. " +
			"They work again once you have it. `ur mux` works with every plan.")
	}
}

func haveUniqueNames(proxies []proxy.Proxy) bool {
	seen := make(map[string]bool, len(proxies))
	for _, listed := range proxies {
		name := text.Fold(listed.Name)
		if name == "" || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

func (app *App) proxyURLCommand() *cobra.Command {
	var onlyHTTP, onlySOCKS, asJSON bool
	command := &cobra.Command{
		Use:     "url [name]",
		Aliases: []string{"urls"},
		Short:   "Print a proxy's HTTP and SOCKS URLs",
		Long: "Print the URLs to paste into a program that supports proxies.\n\n" +
			"The HTTP URL starts with https:// because the connection to the proxy is encrypted. " +
			"If a program doesn't accept it, use the SOCKS URL. " +
			"Anyone who has a proxy's URL can use the proxy, so treat it like a password.",
		Example: "ur proxy url germany\ncurl --proxy \"$(ur proxy url germany --http)\" https://example.com",
		Args: func(command *cobra.Command, _ []string) error {
			return excludingFlags(command, "http", "socks", "json")
		},
		RunE: func(command *cobra.Command, arguments []string) error {
			_, proxies, needsPro, err := app.listProxies(command.Context())
			if err != nil {
				return err
			}
			if len(proxies) == 0 {
				return errors.New(sayNoProxies(needsPro))
			}
			chosen, err := app.chooseProxy(command.Context(), proxies, strings.Join(arguments, " "))
			if err != nil {
				return err
			}
			app.noteNeedsPro(needsPro)
			switch {
			case onlyHTTP:
				return app.printURL(chosen, "HTTP", chosen.HTTPURL)
			case onlySOCKS:
				return app.printURL(chosen, "SOCKS", chosen.SOCKSURL)
			}
			return app.showURLs(chosen, asJSON)
		},
	}
	command.Flags().BoolVar(&onlyHTTP, "http", false, "Print only the HTTP URL")
	command.Flags().BoolVar(&onlySOCKS, "socks", false, "Print only the SOCKS URL")
	addJSONFlag(command, &asJSON)
	command.MarkFlagsMutuallyExclusive("http", "socks", "json")
	return command
}

// chooseProxy finds the proxy that the user named, or asks which one.
func (app *App) chooseProxy(ctx context.Context, proxies []proxy.Proxy, reference string) (proxy.Proxy, error) {
	if strings.TrimSpace(reference) != "" {
		return proxy.Find(proxies, reference)
	}
	if !app.Interactive {
		return proxy.Proxy{}, errors.New("say which proxy you mean. Run `ur proxy list` to see yours")
	}
	chosen, err := app.Prompter.ChooseOne(ctx, "Which proxy?", "", proxyChoices(proxies, proxyLabels(proxies)))
	if err != nil {
		return proxy.Proxy{}, err
	}
	return proxies[chosen], nil
}

// proxyLabels describes each proxy, by ID. Proxies that would look the same
// have their IDs added, so that the user can tell them apart.
func proxyLabels(proxies []proxy.Proxy) map[string]string {
	uses := make(map[string]int, len(proxies))
	for _, listed := range proxies {
		uses[text.Fold(describeProxy(listed))]++
	}
	labels := make(map[string]string, len(proxies))
	for _, listed := range proxies {
		label := describeProxy(listed)
		if uses[text.Fold(label)] > 1 {
			label += " " + text.Printable(listed.ID)
		}
		labels[listed.ID] = label
	}
	return labels
}

// proxyChoices returns the labels of the proxies in order.
func proxyChoices(proxies []proxy.Proxy, labels map[string]string) []string {
	choices := make([]string, 0, len(proxies))
	for _, listed := range proxies {
		choices = append(choices, labels[listed.ID])
	}
	return choices
}

func describeProxy(described proxy.Proxy) string {
	exits := describeExits(cmp.Or(described.Location, "location unknown"), described.ResidentialOnly)
	return fmt.Sprintf("%s (%s)", cmp.Or(described.Name, text.Printable(described.ID)), exits)
}

// describeExits says where a proxy comes out, and through what.
func describeExits(place string, residentialOnly bool) string {
	if residentialOnly {
		return place + ", residential only"
	}
	return place
}

func (app *App) printURL(chosen proxy.Proxy, kind, address string) error {
	if address == "" {
		return missingURLError(chosen, kind)
	}
	if _, err := fmt.Fprintln(app.Stdout, address); err != nil {
		return fmt.Errorf("couldn't print the URL: %w", err)
	}
	return nil
}

func missingURLError(chosen proxy.Proxy, kind string) error {
	message := fmt.Sprintf("URnetwork gave no %s URL for %q", kind, cmp.Or(chosen.Name, chosen.ID))
	if kind == "SOCKS" {
		message += ". SOCKS needs a plan that includes it"
	}
	return errors.New(message)
}

func (app *App) showURLs(chosen proxy.Proxy, asJSON bool) error {
	if chosen.HTTPURL == "" {
		return missingURLError(chosen, "HTTP")
	}
	if asJSON {
		converted := newProxyOutput(chosen)
		converted.HTTPURL = chosen.HTTPURL
		converted.SOCKSURL = chosen.SOCKSURL
		return writeJSON(app.Stdout, converted)
	}
	socksURL := cmp.Or(chosen.SOCKSURL, "not included in your plan")
	if _, err := fmt.Fprintf(app.Stdout, "HTTP   %s\nSOCKS  %s\n", chosen.HTTPURL, socksURL); err != nil {
		return fmt.Errorf("couldn't print the URLs: %w", err)
	}
	return nil
}

func newProxyOutput(converted proxy.Proxy) proxyOutput {
	output := proxyOutput{ID: converted.ID, Name: converted.Name, Location: converted.Location, Created: inUTC(converted.Created)}
	if converted.IsRecorded {
		output.ResidentialOnly = &converted.ResidentialOnly
	}
	return output
}

func (app *App) proxyRemoveCommand() *cobra.Command {
	var skipConfirmation bool
	command := &cobra.Command{
		Use:     "remove [name]...",
		Aliases: []string{"rm", "delete"},
		Short:   "Remove proxies for good",
		Long: "Remove one or more proxies for good. Anything that uses them stops working.\n\n" +
			"Leave the name out to pick from a list.",
		Example: "ur proxy remove germany\nur proxy remove germany japan --yes",
		RunE: func(command *cobra.Command, arguments []string) error {
			return app.removeProxies(command.Context(), arguments, skipConfirmation)
		},
	}
	command.Flags().BoolVarP(&skipConfirmation, "yes", "y", false, "Don't ask for confirmation")
	return command
}

func (app *App) removeProxies(ctx context.Context, references []string, skipConfirmation bool) error {
	if !app.Interactive && len(references) == 0 {
		return errors.New("say which proxies to remove. Run `ur proxy list` to see yours")
	}
	if !app.Interactive && !skipConfirmation {
		return errors.New("add --yes to remove proxies from a script")
	}
	client, proxies, _, err := app.listProxies(ctx)
	if err != nil {
		return err
	}
	chosen, err := app.chooseProxiesToRemove(ctx, proxies, references)
	if err != nil {
		return err
	}
	if !skipConfirmation {
		if err := app.confirmRemoval(ctx, proxyChoices(chosen, proxyLabels(proxies))); err != nil {
			return err
		}
	}
	var failures []error
	for index, unwanted := range chosen {
		name := cmp.Or(unwanted.Name, unwanted.ID)
		err := client.RemoveProxy(ctx, unwanted.ID)
		if err == nil {
			app.note("Removed %q.", name)
			continue
		}
		failures = append(failures,
			failedChange(err, fmt.Sprintf("remove %q", name), fmt.Sprintf("the proxy %q was removed", name), listOfProxies))
		var refusal *api.RefusalError
		var unknownOutcome *api.UnknownOutcomeError
		if !errors.As(err, &refusal) || errors.As(err, &unknownOutcome) {
			if untried := chosen[index+1:]; len(untried) > 0 {
				failures = append(failures, fmt.Errorf("ur didn't try to remove %s", quotedNames(untried)))
			}
			break
		}
		// This one can't be removed, which says nothing about the others.
	}
	return errors.Join(failures...)
}

// quotedNames lists what some proxies are called.
func quotedNames(proxies []proxy.Proxy) string {
	names := make([]string, 0, len(proxies))
	for _, named := range proxies {
		names = append(names, strconv.Quote(cmp.Or(named.Name, named.ID)))
	}
	return strings.Join(names, ", ")
}

func (app *App) chooseProxiesToRemove(
	ctx context.Context, proxies []proxy.Proxy, references []string,
) ([]proxy.Proxy, error) {
	if len(references) == 0 {
		if len(proxies) == 0 {
			return nil, errors.New("you have no proxies to remove")
		}
		indexes, err := app.Prompter.ChooseSeveral(ctx, "Which proxies do you want to remove?",
			"Press space to select, then enter.", proxyChoices(proxies, proxyLabels(proxies)))
		if err != nil {
			return nil, err
		}
		chosen := make([]proxy.Proxy, 0, len(indexes))
		for _, index := range indexes {
			chosen = append(chosen, proxies[index])
		}
		return chosen, nil
	}
	// Every name is looked up before anything is removed, so that a typing
	// mistake doesn't leave the job half done.
	return findProxies(proxies, references)
}

// findProxies returns the proxies that some arguments name, each of them once. A name with
// spaces is several arguments when it has no quotes.
func findProxies(proxies []proxy.Proxy, references []string) ([]proxy.Proxy, error) {
	// Removing is for good, so arguments that all name a proxy by themselves mean those,
	// even if there is also one that has all of them as its name.
	mostWords := 1
	if slices.ContainsFunc(references, func(reference string) bool { _, err := proxy.Find(proxies, reference); return err != nil }) {
		mostWords = len(references)
	}
	var chosen []proxy.Proxy
	for len(references) > 0 {
		found, used, err := firstProxy(proxies, references[:min(mostWords, len(references))])
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(chosen, func(earlier proxy.Proxy) bool { return earlier.ID == found.ID }) {
			chosen = append(chosen, found)
		}
		references = references[used:]
	}
	return chosen, nil
}

// firstProxy finds the proxy that the first arguments name, and says how many of them
// that took, which is as many as it can.
func firstProxy(proxies []proxy.Proxy, references []string) (found proxy.Proxy, used int, err error) {
	for used = len(references); used > 0; used-- {
		found, err = proxy.Find(proxies, strings.Join(references[:used], " "))
		var notFound *proxy.NotFoundError
		if !errors.As(err, &notFound) {
			return found, used, err
		}
	}
	return proxy.Proxy{}, 0, err
}

func (app *App) confirmRemoval(ctx context.Context, labels []string) error {
	question := fmt.Sprintf("Remove %d proxies for good?", len(labels))
	description := "Anything that uses them will stop working:\n" + strings.Join(labels, "\n")
	if len(labels) == 1 {
		question = fmt.Sprintf("Remove %s for good?", labels[0])
		description = "Anything that uses it will stop working."
	}
	agreed, err := app.Prompter.Confirm(ctx, question, description, "Remove")
	if err != nil {
		return err
	}
	if !agreed {
		return errCancelled
	}
	return nil
}
