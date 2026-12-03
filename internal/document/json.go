package document

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
)

// WriteIndentedJSON writes the layout using the standard JSON v2 streaming
// encoder with the legacy v1 representation rules. The v1 options preserve
// omitempty and number/string behavior used by the existing layout contract.
// A final newline matches json.MarshalIndent followed by append('\n').
func WriteIndentedJSON(w io.Writer, value any) error {
	if w == nil {
		return errors.New("layout JSON requires a writer")
	}
	checked := checkedWriter{writer: w}
	if err := jsonv2.MarshalWrite(
		checked,
		value,
		json.DefaultOptionsV1(),
		jsontext.Multiline(true),
		jsontext.WithIndent("  "),
	); err != nil {
		return err
	}
	_, err := io.WriteString(checked, "\n")
	return err
}

type checkedWriter struct{ writer io.Writer }

func (w checkedWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	if n < 0 || n > len(p) {
		return 0, io.ErrShortWrite
	}
	if err == nil && n != len(p) {
		return n, io.ErrShortWrite
	}
	return n, err
}
