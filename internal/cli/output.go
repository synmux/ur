package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/synmux/ur/internal/text"
)

const columnGap = "  "

var headingStyle = lipgloss.NewStyle().Bold(true)

// writeTable prints rows in columns under their headings.
func writeTable(output io.Writer, headings []string, rows [][]string) error {
	widths := columnWidths(headings, rows)
	if _, err := lipgloss.Fprintln(output, headingStyle.Render(alignRow(headings, widths))); err != nil {
		return fmt.Errorf("couldn't print the table: %w", err)
	}
	for _, row := range rows {
		if _, err := fmt.Fprintln(output, alignRow(row, widths)); err != nil {
			return fmt.Errorf("couldn't print the table: %w", err)
		}
	}
	return nil
}

// columnWidths returns how wide each column must be to hold its cells.
func columnWidths(headings []string, rows [][]string) []int {
	widths := make([]int, len(headings))
	for column, heading := range headings {
		widths[column] = lipgloss.Width(heading)
		for _, row := range rows {
			widths[column] = max(widths[column], lipgloss.Width(row[column]))
		}
	}
	return widths
}

func alignRow(cells []string, widths []int) string {
	var line strings.Builder
	for column, cell := range cells {
		line.WriteString(cell)
		line.WriteString(strings.Repeat(" ", widths[column]-lipgloss.Width(cell)))
		line.WriteString(columnGap)
	}
	return strings.TrimRight(line.String(), " ")
}

// card is what is known about one thing, on a line for each detail.
type card struct {
	title   string
	details []detail
}

type detail struct{ label, value string }

// add adds a detail, unless there is nothing to say. The value can come from the
// API. Without a label, it goes under the value before it.
func (described *card) add(label, value string) {
	if value = text.Printable(value); value != "" {
		described.details = append(described.details, detail{label, value})
	}
}

const (
	cardIndent = "  "
	// cardWidth keeps long values readable. It doesn't depend on the terminal, so
	// that the output is the same in a file.
	cardWidth = 80
)

// writeCards prints cards with an empty line between them. Their values line up.
func writeCards(output io.Writer, cards []card) error {
	widest := 0
	for _, printed := range cards {
		for _, line := range printed.details {
			widest = max(widest, lipgloss.Width(line.label))
		}
	}
	valueIndent := strings.Repeat(" ", len(cardIndent)+widest+len(columnGap))
	var lines strings.Builder
	for position, printed := range cards {
		if position > 0 {
			lines.WriteString("\n")
		}
		lines.WriteString(headingStyle.Render(printed.title) + "\n")
		for _, line := range printed.details {
			label := cardIndent + line.label + strings.Repeat(" ", widest-lipgloss.Width(line.label)) + columnGap
			value := ansi.Wrap(line.value, cardWidth-len(valueIndent), "")
			lines.WriteString(label + strings.ReplaceAll(value, "\n", "\n"+valueIndent) + "\n")
		}
	}
	if _, err := lipgloss.Fprint(output, lines.String()); err != nil {
		return fmt.Errorf("couldn't print the result: %w", err)
	}
	return nil
}

// writeJSON prints a value for other programs to read.
func writeJSON(output io.Writer, value any) error {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("couldn't print the result as JSON: %w", err)
	}
	if _, err := io.WriteString(output, text.EscapeInJSON(encoded.String())); err != nil {
		return fmt.Errorf("couldn't print the result as JSON: %w", err)
	}
	return nil
}

// formatBytes shows an amount of data in the units that URnetwork sells it in,
// where a TiB is 1,024 GiB.
func formatBytes(count int64) string {
	const step = 1024
	// From here on, two decimals would round up to 1024.00 of the smaller unit.
	const roundsUpToStep = step - 0.005
	if count < step {
		return fmt.Sprintf("%d B", count)
	}
	amount, unit := float64(count), ""
	for _, unit = range []string{"KiB", "MiB", "GiB", "TiB", "PiB"} {
		amount /= step
		if amount < roundsUpToStep {
			break
		}
	}
	return fmt.Sprintf("%.2f %s", amount, unit)
}

func formatDate(moment time.Time) string {
	if moment.IsZero() {
		return "unknown"
	}
	return moment.Local().Format("2 Jan 2006")
}

// formatTime shows when something happened, with the date unless that is a given
// day.
func formatTime(moment, day time.Time) string {
	moment = moment.Local()
	if formatDate(moment) == formatDate(day) {
		return moment.Format(time.TimeOnly)
	}
	return moment.Format("2 Jan " + time.TimeOnly)
}
