package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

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
