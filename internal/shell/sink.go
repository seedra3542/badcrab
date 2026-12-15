package shell

import (
	"io"
	"strings"
)

// Sink receives a command's output.
type Sink interface {
	Emit(v any)        // one output value (a line of text, a record, a number ...)
	Writer() io.Writer // raw byte stream (for external programs / echo -n)
	Close()            // flush partial lines
}

// ---- collectSink gathers values for the next pipeline stage or $( ).

type collectSink struct {
	vals []any
	buf  strings.Builder
}

func (s *collectSink) Emit(v any) {
	s.flushPartial()
	switch x := v.(type) {
	case nil:
	case []any:
		for _, e := range x {
			s.Emit(e)
		}
	default:
		s.vals = append(s.vals, v)
	}
}

func (s *collectSink) flushPartial() {
	if s.buf.Len() > 0 {
		s.vals = append(s.vals, s.buf.String())
		s.buf.Reset()
	}
}

func (s *collectSink) Writer() io.Writer { return (*collectWriter)(s) }
func (s *collectSink) Close()            { s.flushPartial() }

type collectWriter collectSink

func (w *collectWriter) Write(b []byte) (int, error) {
	s := (*collectSink)(w)
	text := string(b)
	for {
		i := strings.IndexByte(text, '\n')
		if i < 0 {
			s.buf.WriteString(text)
			break
		}
		s.buf.WriteString(strings.TrimSuffix(text[:i], "\r"))
		s.vals = append(s.vals, s.buf.String())
		s.buf.Reset()
		text = text[i+1:]
	}
	return len(b), nil
}

// ---- writerSink prints to an io.Writer (terminal or file), formatting records.

type writerSink struct {
	w     io.Writer
	objs  []any
	width func() int
	color bool
}

func (s *writerSink) Emit(v any) {
	switch x := v.(type) {
	case nil:
	case string:
		s.flushObjs()
		io.WriteString(s.w, x+"\n")
	case *Record:
		s.objs = append(s.objs, x)
	case []any:
		for _, e := range x {
			s.Emit(e)
		}
	default:
		s.flushObjs()
		io.WriteString(s.w, ToStr(x)+"\n")
	}
}

func (s *writerSink) flushObjs() {
	if len(s.objs) == 0 {
		return
	}
	w := 80
	if s.width != nil {
		w = s.width()
	}
	io.WriteString(s.w, Format(s.objs, w, s.color))
	s.objs = nil
}

func (s *writerSink) Writer() io.Writer {
	s.flushObjs()
	return s.w
}
func (s *writerSink) Close() { s.flushObjs() }

// ---- discardSink drops everything.

type discardSink struct{}

func (discardSink) Emit(any)          {}
func (discardSink) Writer() io.Writer { return io.Discard }
func (discardSink) Close()            {}
