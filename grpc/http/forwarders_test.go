package http

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type testStruct struct {
	Metadata *testStruct `json:"metadata,omitempty"`
	Spec     *testStruct `json:"spec,omitempty"`
	Source   *testStruct `json:"source,omitempty"`
	Status   *testStruct `json:"status,omitempty"`

	Name    string `json:"name,omitempty"`
	Path    string `json:"path,omitempty"`
	Message string `json:"message,omitempty"`
}

var testVal = testStruct{
	Metadata: &testStruct{Name: "test"},
	Spec: &testStruct{
		Source: &testStruct{
			Path: "test_path",
		},
	},
	Status: &testStruct{
		Message: "Failed",
	},
}

func TestMarshalerIncludeFields(t *testing.T) {
	m := messageMarshaler{fields: map[string]interface{}{
		"metadata.name": true,
		"spec.source":   true,
	}, exclude: false}

	out, err := m.Marshal(testVal)

	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"name":"test"},"spec":{"source":{"path":"test_path"}}}`, string(out))
}

func TestMarshalerExcludeFields(t *testing.T) {
	m := messageMarshaler{fields: map[string]interface{}{
		"metadata.name": true,
	}, exclude: true}

	out, err := m.Marshal(testVal)

	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{},"spec":{"source":{"path":"test_path"}},"status":{"message":"Failed"}}`, string(out))
}

func TestMarshalerSSE(t *testing.T) {
	m := messageMarshaler{isSSE: true}

	out, err := m.Marshal(testVal)

	require.NoError(t, err)
	assert.Equal(t, `data: {"metadata":{"name":"test"},"spec":{"source":{"path":"test_path"}},"status":{"message":"Failed"}} 

`, string(out))
}

var flushed bool

type flusher struct {
	w *bufio.Writer
}

func (f *flusher) Flush() {
	err := f.w.Flush()
	if err != nil {
		panic(err)
	}

	flushed = true
}

func TestFlushSuccess(t *testing.T) {
	flushed = false

	var buf bytes.Buffer
	_, _ = fmt.Fprintf(&buf, "Size: %d MB.", 85)
	f := flusher{w: bufio.NewWriter(&buf)}
	flush(&f)

	assert.True(t, flushed)
}

func TestFlushFailed(t *testing.T) {
	flushed = false

	f := flusher{}
	flush(&f)

	assert.False(t, flushed)
}

// The stream forwarder skips a message when its encoding equals the last message sent for its
// key, and sends it when it differs.
func TestStreamForwarderSkipsUnchangedMessages(t *testing.T) {
	var msgs []proto.Message
	for _, v := range []string{"a1", "b1", "a1", "a2", "a2", "b1", "b2", "a1"} {
		msgs = append(msgs, wrapperspb.String(v))
	}
	recv := func() (proto.Message, error) {
		if len(msgs) == 0 {
			return nil, io.EOF
		}
		msg := msgs[0]
		msgs = msgs[1:]
		return msg, nil
	}
	key := func(msg proto.Message) (string, error) {
		return msg.(*wrapperspb.StringValue).GetValue()[:1], nil
	}
	req := httptest.NewRequest(http.MethodGet, "/stream?fields=result.value", http.NoBody)
	w := httptest.NewRecorder()
	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})

	NewStreamForwarder(key)(ctx, runtime.NewServeMux(), nil, w, req, recv)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{"a1", "b1", "a2", "b2", "a1"}, streamedValues(t, w.Body))
}

// streamedValues returns the value of each result a stream forwarder wrote.
func streamedValues(t *testing.T, body io.Reader) []string {
	t.Helper()
	var values []string
	dec := json.NewDecoder(body)
	for dec.More() {
		var chunk struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		require.NoError(t, dec.Decode(&chunk))
		values = append(values, chunk.Result.Value)
	}
	return values
}
