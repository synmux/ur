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
	widths := make([]int, len(headings))
	for column, heading := range headings {
		widths[column] = lipgloss.Width(heading)
		for _, row := range rows {
			widths[column] = max(widths[column], lipgloss.Width(row[column]))
		}
	}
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

func formatDate(moment time.Time) string {
	if moment.IsZero() {
		return "unknown"
	}
	return moment.Local().Format("2 Jan 2006")
}
