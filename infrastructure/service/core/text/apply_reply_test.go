package coretext_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
	textgeneratecontent "github.com/jahrulnr/nusashell/infrastructure/service/core/text/generatecontent"
	textmessages "github.com/jahrulnr/nusashell/infrastructure/service/core/text/messages"
	textresponses "github.com/jahrulnr/nusashell/infrastructure/service/core/text/responses"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// convState renders everything a text-model attempt used to write into the
// conversation — messages, usage, the cache refusal — so one comparison
// proves Send changed none of it.
func convState(conv *aggregate.Conversation) string {
	var sb strings.Builder
	for _, m := range conv.Messages() {
		fmt.Fprintf(&sb, "%s:%s|", m.Role(), m.Content())
	}
	u := conv.Usage()
	fmt.Fprintf(&sb, " usage=%d/%d/%d/%d refused=%v",
		u.InputTokens(), u.CacheReadTokens(), u.CacheWriteTokens(), u.OutputTokens(), conv.PromptCacheRejected())
	return sb.String()
}

// TestSendNeverChangesTheConversation is the contract every wire shares:
// Send reads conv and answers an entity.TextReply — it never appends the
// reply, adds usage, or flips the prompt-cache refusal itself. Whatever the
// attempt produced (an answer, a billed refusal, an error, a partial kept
// beside a cancel) rides the reply, and Conversation.ApplyReply records it
// once.
func TestSendNeverChangesTheConversation(t *testing.T) {
	type wireCase struct {
		name          string
		style         enum.Style
		model         string
		build         func(coretext.Options) dservice.TextModelService
		okUnary       string
		okStream      string
		emptyUnary    string
		emptyStream   string
		streamErr     string
		partialStream string
		// cacheRefusal wires retry a refused prompt-cache option; the
		// reply reports the refusal instead of the conversation.
		cacheRefusal bool
	}
	wires := []wireCase{
		{
			name: "completion", style: enum.StyleCompletion, model: "m-text",
			build: func(o coretext.Options) dservice.TextModelService { return textcompletion.New(o) },
			okUnary: `{"choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],` +
				`"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
			okStream: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hel\"}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lo\"}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\n" +
				"data: [DONE]\n\n",
			emptyUnary: `{"choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"stop"}],` +
				`"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`,
			emptyStream: "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":3}}\n\n" +
				"data: [DONE]\n\n",
			streamErr:     "data: {\"error\":{\"message\":\"boom\",\"type\":\"server_error\"}}\n\n",
			partialStream: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"part\"}}]}\n\n",
			cacheRefusal:  true,
		},
		{
			name: "messages", style: enum.StyleMessages, model: "claude-opus-5-6",
			build: func(o coretext.Options) dservice.TextModelService { return textmessages.New(o) },
			okUnary: `{"content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn",` +
				`"usage":{"input_tokens":10,"output_tokens":5}}`,
			okStream: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n" +
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
			emptyUnary: `{"content":[],"stop_reason":"end_turn","usage":{"input_tokens":7,"output_tokens":3}}`,
			emptyStream: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"content\":[],\"usage\":{\"input_tokens\":7,\"output_tokens\":1}}}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
			streamErr: "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"boom\"}}\n\n",
			partialStream: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n" +
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"part\"}}\n\n",
			cacheRefusal: true,
		},
		{
			name: "responses", style: enum.StyleResponses, model: "gpt-x",
			build: func(o coretext.Options) dservice.TextModelService { return textresponses.New(o) },
			okUnary: `{"status":"completed","output":[{"type":"message","role":"assistant",` +
				`"content":[{"type":"output_text","text":"hello"}]}],` +
				`"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`,
			okStream: "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n",
			emptyUnary:    `{"status":"completed","output":[],"usage":{"input_tokens":7,"output_tokens":3,"total_tokens":10}}`,
			emptyStream:   "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":7,\"output_tokens\":3}}}\n\n",
			streamErr:     "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"boom\"}}}\n\n",
			partialStream: "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"part\"}\n\n",
		},
		{
			name: "generatecontent", style: enum.StyleGenerateContent, model: "gemini-3-flash",
			build: func(o coretext.Options) dservice.TextModelService { return textgeneratecontent.New(o) },
			okUnary: `{"candidates":[{"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}],` +
				`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`,
			okStream: "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]}}]}\n\n" +
				"data: {\"candidates\":[{\"content\":{\"parts\":[]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":5}}\n\n",
			emptyUnary:    `{"candidates":[{"content":{"parts":[]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":3}}`,
			emptyStream:   "data: {\"candidates\":[{\"content\":{\"parts\":[]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":7,\"candidatesTokenCount\":3}}\n\n",
			streamErr:     "data: {\"error\":{\"code\":500,\"message\":\"boom\",\"status\":\"INTERNAL\"}}\n\n",
			partialStream: "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"part\"}]}}]}\n\n",
		},
	}
	errorBody := `{"error":{"message":"boom","type":"server_error"}}`

	for _, w := range wires {
		for _, stream := range []bool{false, true} {
			mode := "unary"
			if stream {
				mode = "stream"
			}
			body := func(unary, sse string) string {
				if stream {
					return sse
				}
				return unary
			}
			// prepare builds the adapter, provider, and a room holding one
			// user message against the given upstream URL.
			prepare := func(t *testing.T, endpoint string) (dservice.TextModelService, aggregate.Provider, *aggregate.Conversation) {
				t.Helper()
				prov, err := aggregate.NewProvider("p1", "p1", endpoint, w.style)
				if err != nil {
					t.Fatal(err)
				}
				if !stream {
					prov.DisableStream()
				}
				svc := w.build(coretext.Options{FileRoot: t.TempDir(), FileStore: repoworkspace.NewLocal(),
					MediaReaders: wire.Readers{Image: "read_media"}})
				conv, err := aggregate.NewConversation("c1")
				if err != nil {
					t.Fatal(err)
				}
				user, err := entity.NewMessage(enum.RoleUser, "hi")
				if err != nil {
					t.Fatal(err)
				}
				conv.Append(user)
				return svc, prov, conv
			}
			// send drives one attempt against a fake upstream and checks the
			// conversation came out byte-for-byte as it went in.
			send := func(t *testing.T, handler http.HandlerFunc, model entity.Model, ctx context.Context, onEvent event.TurnEventHandler) (entity.TextReply, error) {
				t.Helper()
				srv := httptest.NewServer(handler)
				defer srv.Close()
				svc, prov, conv := prepare(t, srv.URL)
				before := convState(conv)
				if ctx == nil {
					ctx = t.Context()
				}
				reply, sendErr := svc.Send(ctx, conv, &prov, "sk-test", "", model, onEvent)
				if after := convState(conv); after != before {
					t.Fatalf("Send changed the conversation:\n before %s\n after  %s", before, after)
				}
				return reply, sendErr
			}
			newModel := func(t *testing.T) entity.Model {
				t.Helper()
				m, err := entity.NewModel(w.model)
				if err != nil {
					t.Fatal(err)
				}
				return m
			}

			t.Run(w.name+"/"+mode+"/success", func(t *testing.T) {
				payload := body(w.okUnary, w.okStream)
				reply, err := send(t, func(rw http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(rw, payload)
				}, newModel(t), nil, nil)
				if err != nil {
					t.Fatalf("Send: %v", err)
				}
				if reply.Message == nil || reply.Message.Content() != "hello" || reply.Message.FinishReason() != enum.FinishReasonStop {
					t.Fatalf("reply message = %+v, want the assistant answer", reply.Message)
				}
				if reply.Usage.InputTokens() != 10 || reply.Usage.OutputTokens() != 5 {
					t.Fatalf("reply usage = %+v, want input 10 / output 5", reply.Usage)
				}
				if reply.PromptCacheRejected {
					t.Fatal("an accepted request must not report a refusal")
				}
			})

			t.Run(w.name+"/"+mode+"/empty-answer", func(t *testing.T) {
				payload := body(w.emptyUnary, w.emptyStream)
				reply, err := send(t, func(rw http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(rw, payload)
				}, newModel(t), nil, nil)
				if err == nil {
					t.Fatal("an empty answer must still fail the attempt")
				}
				if reply.Message != nil {
					t.Fatalf("refused reply kept a message: %+v", reply.Message)
				}
				// The usage rides the reply beside the error: the provider
				// billed it all the same.
				if reply.Usage.InputTokens() != 7 || reply.Usage.OutputTokens() != 3 {
					t.Fatalf("reply usage = %+v, want input 7 / output 3", reply.Usage)
				}
			})

			t.Run(w.name+"/"+mode+"/upstream-error", func(t *testing.T) {
				reply, err := send(t, func(rw http.ResponseWriter, r *http.Request) {
					rw.WriteHeader(http.StatusInternalServerError)
					_, _ = io.WriteString(rw, errorBody)
				}, newModel(t), nil, nil)
				if err == nil {
					t.Fatal("an upstream 500 must fail the attempt")
				}
				if reply != (entity.TextReply{}) {
					t.Fatalf("failed attempt answered a reply: %+v", reply)
				}
			})

			if stream {
				t.Run(w.name+"/stream/stream-error", func(t *testing.T) {
					payload := w.streamErr
					reply, err := send(t, func(rw http.ResponseWriter, r *http.Request) {
						rw.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(rw, payload)
					}, newModel(t), nil, nil)
					if err == nil {
						t.Fatal("an error event must fail the attempt")
					}
					if reply != (entity.TextReply{}) {
						t.Fatalf("failed attempt answered a reply: %+v", reply)
					}
				})

				t.Run(w.name+"/stream/cancel-keeps-partial", func(t *testing.T) {
					payload := w.partialStream
					const cancelCloseRaceAttempts = 20
					for range cancelCloseRaceAttempts {
						ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
						reply, err := send(t, func(rw http.ResponseWriter, r *http.Request) {
							rw.Header().Set("Content-Type", "text/event-stream")
							if fl, ok := rw.(http.Flusher); ok {
								_, _ = io.WriteString(rw, payload)
								fl.Flush()
								<-r.Context().Done()
								return
							}
							_, _ = io.WriteString(rw, payload)
						}, newModel(t), ctx, func(ev event.TurnEvent) {
							if ev.Kind() == enum.TurnEventDelta {
								cancel()
							}
						})
						cancel()
						if err == nil {
							t.Fatal("a canceled stream must fail the attempt")
						}
						if reply.Message == nil || reply.Message.Content() != "part" {
							t.Fatalf("canceled reply message = %+v, want the kept partial", reply.Message)
						}
					}
				})
			} else {
				t.Run(w.name+"/unary/cancel", func(t *testing.T) {
					hit := make(chan struct{})
					release := make(chan struct{})
					srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
						close(hit)
						<-release
					}))
					defer srv.Close()
					svc, prov, conv := prepare(t, srv.URL)
					before := convState(conv)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					type outcome struct {
						reply entity.TextReply
						err   error
					}
					done := make(chan outcome, 1)
					go func() {
						reply, err := svc.Send(ctx, conv, &prov, "sk-test", "", newModel(t), nil)
						done <- outcome{reply, err}
					}()
					select {
					case <-hit:
					case <-time.After(3 * time.Second):
						close(release)
						t.Fatal("request never reached the upstream")
					}
					cancel()
					var got outcome
					select {
					case got = <-done:
					case <-time.After(3 * time.Second):
						close(release)
						t.Fatal("cancel did not unblock Send")
					}
					close(release)
					if got.err == nil {
						t.Fatal("a canceled request must fail the attempt")
					}
					if got.reply != (entity.TextReply{}) {
						t.Fatalf("canceled attempt answered a reply: %+v", got.reply)
					}
					if after := convState(conv); after != before {
						t.Fatalf("Send changed the conversation:\n before %s\n after  %s", before, after)
					}
				})
			}

			if w.cacheRefusal {
				t.Run(w.name+"/"+mode+"/cache-refusal", func(t *testing.T) {
					payload := body(w.okUnary, w.okStream)
					var seen atomic.Int32
					model := newModel(t)
					if w.name == "completion" {
						model.SetPromptCacheDeclared([]string{"5m"})
						model.SetPromptCacheTTL("5m")
					}
					ctx := valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn)
					reply, err := send(t, func(rw http.ResponseWriter, r *http.Request) {
						if seen.Add(1) == 1 {
							// The completion wire refuses the prompt-cache
							// option with a 422 naming its ttl; the messages
							// wire refuses cache_control with a 400.
							if w.name == "completion" {
								rw.WriteHeader(http.StatusUnprocessableEntity)
								_, _ = io.WriteString(rw, `{"error":{"message":"prompt_cache_options ttl is not supported","type":"invalid_request_error"}}`)
								return
							}
							rw.WriteHeader(http.StatusBadRequest)
							_, _ = io.WriteString(rw, `{"error":{"message":"cache_control is not supported","type":"invalid_request_error"}}`)
							return
						}
						_, _ = io.WriteString(rw, payload)
					}, model, ctx, nil)
					if err != nil {
						t.Fatalf("retry without the option must succeed: %v", err)
					}
					if !reply.PromptCacheRejected {
						t.Fatal("the refused option was not reported on the reply")
					}
					if seen.Load() != 2 {
						t.Fatalf("upstream requests = %d, want the refused one and its retry", seen.Load())
					}
				})
			}
		}
	}
}
