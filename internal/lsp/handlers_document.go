// Document open/change/close handlers plus the shared client-edit transport
// helpers (workspace/applyEdit, window/showDocument). The in-editor chat logic
// that used to live here was extracted into chatService (chat_handlers.go);
// these handlers now delegate chat detection to s.chatSvc().

package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"git.buetow.org/hexai/internal/logging"
)

func (s *Server) handleDidOpen(req Request) {
	var p DidOpenTextDocumentParams
	if err := json.Unmarshal(req.Params, &p); err == nil {
		s.setDocument(p.TextDocument.URI, p.TextDocument.Text)
		s.markActivity()
		// Log when an ignored file is opened (document still stored for editor sync)
		if ignored, reason := s.isFileIgnored(p.TextDocument.URI); ignored {
			logging.Logf("lsp ", "file opened (ignored): %s (%s)", p.TextDocument.URI, reason)
		}
	}
}

func (s *Server) handleDidChange(req Request) {
	var p DidChangeTextDocumentParams
	if err := json.Unmarshal(req.Params, &p); err == nil {
		if len(p.ContentChanges) > 0 {
			s.setDocument(p.TextDocument.URI, p.ContentChanges[len(p.ContentChanges)-1].Text)
		}
		s.markActivity()
		// Detect in-editor chat trigger lines and respond inline.
		s.chatSvc().detectAndHandleChat(p.TextDocument.URI)
	}
}

func (s *Server) handleDidClose(req Request) {
	var p DidCloseTextDocumentParams
	if err := json.Unmarshal(req.Params, &p); err == nil {
		s.deleteDocument(p.TextDocument.URI)
		s.chatSvc().prunePrompts(p.TextDocument.URI, nil)
		s.markActivity()
	}
}

// docBeforeAfter returns the full document text split at the given position.
// The returned strings are the text before the cursor (inclusive of anything
// left of the position) and the text after the cursor.
func (s *Server) docBeforeAfter(uri string, pos Position) (string, string) {
	return s.docBeforeAfterLimited(uri, pos, 0)
}

// docBeforeAfterLimited is docBeforeAfter with each side capped at maxBytes
// (0 means no limit). Whole lines nearest to the cursor are kept, so the cut
// falls on a line boundary; only the cursor line itself may be cut, and
// then on a rune boundary. Only the lines that are kept are copied.
func (s *Server) docBeforeAfterLimited(uri string, pos Position, maxBytes int) (string, string) {
	d := s.getDocument(uri)
	if d == nil || len(d.lines) == 0 {
		return "", ""
	}
	line := min(max(pos.Line, 0), len(d.lines)-1)
	col := 0
	if pos.Character > 0 {
		col = utf16OffsetToByteOffset(d.lines[line], pos.Character)
	}
	return textBefore(d.lines, line, col, maxBytes), textAfter(d.lines, line, col, maxBytes)
}

// textBefore joins lines up to byte col of lines[line], keeping at most
// maxBytes (0: unlimited) of whole lines nearest to the cursor.
func textBefore(lines []string, line, col, maxBytes int) string {
	cur := lines[line][:col]
	if maxBytes > 0 && len(cur) >= maxBytes {
		return tailAtRune(cur, maxBytes)
	}
	start, size := line, len(cur)
	for start > 0 {
		n := len(lines[start-1]) + 1
		if maxBytes > 0 && size+n > maxBytes {
			break
		}
		size += n
		start--
	}
	var b strings.Builder
	b.Grow(size)
	for i := start; i < line; i++ {
		b.WriteString(lines[i])
		b.WriteByte('\n')
	}
	b.WriteString(cur)
	return b.String()
}

// textAfter joins lines from byte col of lines[line] onwards, keeping at most
// maxBytes (0: unlimited) of whole lines nearest to the cursor.
func textAfter(lines []string, line, col, maxBytes int) string {
	cur := lines[line][col:]
	if maxBytes > 0 && len(cur) >= maxBytes {
		return headAtRune(cur, maxBytes)
	}
	end, size := line, len(cur)
	for end+1 < len(lines) {
		n := len(lines[end+1]) + 1
		if maxBytes > 0 && size+n > maxBytes {
			break
		}
		size += n
		end++
	}
	var b strings.Builder
	b.Grow(size)
	b.WriteString(cur)
	for i := line + 1; i <= end; i++ {
		b.WriteByte('\n')
		b.WriteString(lines[i])
	}
	return b.String()
}

// clientApplyEdit sends a workspace/applyEdit request to the client.
func (s *Server) clientApplyEdit(label string, edit WorkspaceEdit) {
	params := ApplyWorkspaceEditParams{Label: label, Edit: edit}
	b, err := json.Marshal(params)
	if err != nil {
		logging.Logf("lsp ", "clientApplyEdit: marshal error: %v", err)
		return
	}
	id := s.nextReqID()
	req := Request{JSONRPC: "2.0", ID: id, Method: "workspace/applyEdit"}
	req.Params = b
	s.writeMessage(req)
}

// nextReqID returns a unique json.RawMessage id for server-initiated requests.
func (s *Server) nextReqID() json.RawMessage {
	s.mu.Lock()
	s.nextID++
	idNum := s.nextID
	s.mu.Unlock()
	b, _ := json.Marshal(idNum)
	return b
}

// clientShowDocument asks the client to open/focus a document and select a range.
func (s *Server) clientShowDocument(uri string, sel *Range) {
	var params struct {
		URI       string `json:"uri"`
		External  bool   `json:"external,omitempty"`
		TakeFocus bool   `json:"takeFocus,omitempty"`
		Selection *Range `json:"selection,omitempty"`
	}
	params.URI = uri
	params.TakeFocus = true
	params.Selection = sel
	b, err := json.Marshal(params)
	if err != nil {
		logging.Logf("lsp ", "clientShowDocument: marshal error: %v", err)
		return
	}
	id := s.nextReqID()
	req := Request{JSONRPC: "2.0", ID: id, Method: "window/showDocument"}
	req.Params = b
	s.writeMessage(req)
}

// deferShowDocument schedules a showDocument after a short delay to allow the client
// time to apply any pending edits (e.g., create the file before focusing it).
// The goroutine respects s.serverCtx so it won't write after shutdown.
func (s *Server) deferShowDocument(uri string, sel Range) {
	ctx := s.serverCtx
	if ctx == nil {
		// Fallback for tests that don't set a server context.
		ctx = context.Background()
	}
	s.inflight.Add(1)
	go func() {
		defer s.inflight.Done()
		timer := time.NewTimer(120 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			s.clientShowDocument(uri, &sel)
		case <-ctx.Done():
		}
	}()
}

// clientShowMessage sends a window/showMessage notification. typ follows the
// LSP MessageType values (1 error, 2 warning, 3 info, 4 log).
func (s *Server) clientShowMessage(typ int, message string) {
	b, err := json.Marshal(map[string]any{"type": typ, "message": message})
	if err != nil {
		logging.Logf("lsp ", "clientShowMessage: marshal error: %v", err)
		return
	}
	s.writeMessage(Request{JSONRPC: "2.0", Method: "window/showMessage", Params: b})
}

// notifyLLMFailure tells the user that an asynchronous Hexai feature produced
// nothing, so a failed request does not look like Hexai silently ignoring
// them. Nothing is sent once the server is shutting down.
func (s *Server) notifyLLMFailure(feature string, err error) {
	if s.serverCtx != nil && s.serverCtx.Err() != nil {
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	msg := "Hexai: " + feature + " returned no result"
	if err != nil {
		msg = "Hexai: " + feature + " failed: " + err.Error()
	}
	s.clientShowMessage(2, msg)
}
