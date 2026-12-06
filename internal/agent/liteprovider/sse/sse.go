//go:build liteprovider

// Package sse implements a minimal Server-Sent Events decoder.
package sse

import (
	"bufio"
	"io"
	"strings"
)

// Event is a single decoded Server-Sent Event.
type Event struct {
	Type  string
	Data  []byte
	ID    string
	Retry string
}

// Decoder reads Server-Sent Events from an io.Reader.
type Decoder struct {
	r        *bufio.Reader
	event    Event
	hasEvent bool
	hasData  bool
}

// NewDecoder returns a Decoder that reads events from r.
func NewDecoder(r io.Reader) *Decoder {
	return &Decoder{r: bufio.NewReader(r)}
}

// Next returns the next event. It returns io.EOF at the clean end of the
// stream, after flushing any event that was not terminated by a blank line.
func (d *Decoder) Next() (Event, error) {
	for {
		line, err := d.readLine()

		if err != nil && len(line) == 0 {
			if d.hasEvent {
				return d.flush(), nil
			}
			return Event{}, err
		}

		if line == "" {
			if d.hasEvent {
				return d.flush(), nil
			}
			continue
		}

		d.parseLine(line)
	}
}

func (d *Decoder) readLine() (string, error) {
	line, err := d.r.ReadString('\n')
	if err != nil {
		if len(line) == 0 {
			return "", err
		}
		// A final line without a trailing newline is still a line.
	}
	line = strings.TrimSuffix(line, "\n")
	line = strings.TrimSuffix(line, "\r")
	return line, err
}

func (d *Decoder) parseLine(line string) {
	if strings.HasPrefix(line, ":") {
		// Comment; ignored.
		return
	}

	field, value, ok := strings.Cut(line, ":")
	if !ok {
		// A line without a colon is a field with an empty value.
		value = ""
	}
	if strings.HasPrefix(value, " ") {
		value = value[1:]
	}

	switch field {
	case "event":
		d.event.Type = value
		d.hasEvent = true
	case "data":
		if !d.hasData {
			d.event.Data = []byte{}
			d.hasData = true
		}
		d.event.Data = append(d.event.Data, '\n')
		d.event.Data = append(d.event.Data, value...)
		d.hasEvent = true
	case "id":
		d.event.ID = value
		d.hasEvent = true
	case "retry":
		d.event.Retry = value
		d.hasEvent = true
	default:
		// Unknown fields (including a bare line) are ignored per the
		// SSE specification.
	}
}

func (d *Decoder) flush() Event {
	ev := d.event
	if d.hasData && len(ev.Data) > 0 {
		// Drop the leading newline added before the first data line.
		ev.Data = ev.Data[1:]
	}
	d.event = Event{}
	d.hasEvent = false
	d.hasData = false
	return ev
}
