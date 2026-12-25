package main

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/olekukonko/tablewriter"
	"github.com/olekukonko/tablewriter/tw"
	"github.com/spf13/pflag"
)

// newTable returns an ASCII table writer for plain output that never wraps
// cell text. align sets the alignment of each column's rows; headers are
// printed as given and centered.
func newTable(w io.Writer, align ...tw.Align) *tablewriter.Table {
	return tablewriter.NewTable(w,
		tablewriter.WithSymbols(tw.NewSymbols(tw.StyleASCII)),
		tablewriter.WithHeaderAutoFormat(tw.Off),
		tablewriter.WithHeaderAutoWrap(tw.WrapNone),
		tablewriter.WithHeaderAlignment(tw.AlignCenter),
		tablewriter.WithRowAutoWrap(tw.WrapNone),
		tablewriter.WithRowAlignmentConfig(tw.CellAlignment{PerColumn: align}),
	)
}

// the selected output Format
var outputFormat string

const (
	outputFormatVideoIDs = "video-ids"
	outputFormatPlain    = "plain"
	outputFormatJSON     = "json"
	outputFormatXML      = "xml"
)

var outputFormats = []string{outputFormatPlain, outputFormatJSON, outputFormatXML}

func addFormatFlag(flagSet *pflag.FlagSet, extraFormats ...string) {
	formats := append(slices.Clone(outputFormats), extraFormats...)
	flagSet.StringVarP(&outputFormat, "format", "f", outputFormatPlain, "The output format ("+strings.Join(formats, "/")+")")
}

func checkOutputFormat(extraFormats ...string) error {
	if slices.Contains(outputFormats, outputFormat) || slices.Contains(extraFormats, outputFormat) {
		return nil
	}

	return errInvalidFormat(outputFormat)
}

type outputWriter func(w io.Writer) error

func writeOutput(w io.Writer, v any, writers map[string]outputWriter) error {
	switch outputFormat {
	case outputFormatJSON:
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(v)
	case outputFormatXML:
		return xml.NewEncoder(w).Encode(v)
	default:
		writer, ok := writers[outputFormat]
		if !ok {
			return errInvalidFormat(outputFormat)
		}
		return writer(w)
	}
}

type errInvalidFormat string

func (err errInvalidFormat) Error() string {
	return fmt.Sprintf("invalid output format: %s", string(err))
}
