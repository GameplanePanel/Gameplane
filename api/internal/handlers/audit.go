package handlers

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
)

// MountAudit registers the audit log API handlers.
func MountAudit(r chi.Router, a *audit.Auditor) {
	r.Get("/admin/audit", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		limit, _ := strconv.Atoi(req.URL.Query().Get("limit"))
		// Clamp the untrusted limit value before passing to the store layer.
		if limit <= 0 || limit > audit.MaxAuditPageSize {
			limit = audit.DefaultAuditPageSize
		}
		before, _ := strconv.ParseInt(req.URL.Query().Get("before"), 10, 64)
		events, err := a.Page(req, limit, before)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		audit.WriteJSON(w, events)
	})

	// Verify re-walks the tamper-evidence hash chain and reports the first
	// broken link, if any — the backend half of detecting a DB-level
	// UPDATE/DELETE against audit_events. The dashboard integrity banner
	// that surfaces this is a separate follow-up.
	r.Get("/admin/audit/verify", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		result, err := a.Verify(req.Context())
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		audit.WriteJSON(w, result)
	})

	// Export streams the audit log as a CSV or JSON download. Unlike the
	// paginated /admin/audit view, this gives the whole matching trail in one
	// request for archival or an external pipeline. Release the database
	// between bounded reads and before writing to a slow client.
	//
	// The optional actor/method/status filters mirror the dashboard's audit
	// page, so "filter, then export" yields those rows and no others.
	r.Get("/admin/audit/export", func(w http.ResponseWriter, req *http.Request) {
		format := strings.ToLower(req.URL.Query().Get("format"))
		if format == "" {
			format = "csv"
		}
		filter, err := parseStreamFilter(req)
		if err != nil {
			httperr.WriteCode(w, req, http.StatusBadRequest, err)
			return
		}
		stamp := time.Now().UTC().Format("20060102-150405")

		if format != "csv" && format != "json" {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("format must be csv or json"))
			return
		}
		ctx := req.Context()
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="gameplane-audit-%s.%s"`, stamp, format))
		dst := &auditExportWriter{ctx: ctx, w: w}
		// Interrupt a client stalled inside Write when its stream grant
		// expires. Finish the callback before the server can reuse the writer.
		rc := http.NewResponseController(w)
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			defer close(done)
			_ = rc.SetWriteDeadline(time.Now())
		})
		defer func() {
			if !stop() {
				<-done
			}
		}()
		if format == "csv" {
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			err = streamAuditCSV(ctx, dst, a, filter)
		} else {
			w.Header().Set("Content-Type", "application/json")
			err = streamAuditJSON(ctx, dst, a, filter)
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			return
		}
		if !dst.started && ctx.Err() == nil {
			w.Header().Del("Content-Disposition")
			w.Header().Del("Content-Type")
			httperr.Write(w, req, err)
			return
		}
		// As for backup archives, a normal end of body would pass off
		// partial data as a complete download.
		slog.Warn("audit export interrupted", "format", format, "err", err)
		panic(http.ErrAbortHandler)
	})
}

type auditExportWriter struct {
	ctx     context.Context
	w       io.Writer
	started bool
}

func (dst *auditExportWriter) Write(p []byte) (int, error) {
	if err := dst.ctx.Err(); err != nil {
		return 0, err
	}
	dst.started = true
	return dst.w.Write(p)
}

// Quoting separates CSV cells but does not make spreadsheet expressions
// literal. Mark ambiguous text visibly and escape the marker itself. The
// stored event, the chain and the JSON export always use the original text.
func auditCSVText(value string) string {
	const marker = "[text] "
	if strings.HasPrefix(value, marker) {
		return marker + value
	}
	for _, ch := range value {
		switch ch {
		case '=', '+', '-', '@', '＝', '＋', '－', '＠', '\t', '\r', '\n':
			return marker + value
		}
		if !unicode.IsSpace(ch) && !unicode.IsControl(ch) && !unicode.Is(unicode.Cf, ch) {
			break
		}
	}
	return value
}

func streamAuditCSV(ctx context.Context, dst io.Writer, a *audit.Auditor, filter audit.StreamFilter) error {
	cw := csv.NewWriter(dst)
	if err := cw.Write([]string{"id", "ts", "actor", "method", "path", "target", "status", "ip", "reason"}); err != nil {
		return err
	}
	err := a.Stream(ctx, filter, func(e audit.Event) error {
		return cw.Write([]string{
			strconv.FormatInt(e.ID, 10), auditCSVText(e.TS), auditCSVText(e.Actor),
			auditCSVText(e.Method), auditCSVText(e.Path), auditCSVText(e.Target),
			strconv.Itoa(e.Status), auditCSVText(e.IP), auditCSVText(e.Reason),
		})
	})
	if err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

func streamAuditJSON(ctx context.Context, dst io.Writer, a *audit.Auditor, filter audit.StreamFilter) error {
	bw := bufio.NewWriter(dst)
	if err := bw.WriteByte('['); err != nil {
		return err
	}
	first := true
	err := a.Stream(ctx, filter, func(e audit.Event) error {
		if !first {
			if err := bw.WriteByte(','); err != nil {
				return err
			}
		}
		first = false
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		_, err = bw.Write(b)
		return err
	})
	if err != nil {
		return err
	}
	if err := bw.WriteByte(']'); err != nil {
		return err
	}
	return bw.Flush()
}

// exportMethods is the set a caller may filter on. Restricting it keeps an
// arbitrary string out of the query and matches the dashboard's dropdown.
var exportMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true,
}

// parseStreamFilter maps the export query string onto an audit.StreamFilter.
// Unknown or empty values mean "no filter" rather than "match nothing", so a
// bare /admin/audit/export still exports the whole table.
func parseStreamFilter(req *http.Request) (audit.StreamFilter, error) {
	q, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return audit.StreamFilter{}, errors.New("invalid audit export query")
	}
	f := audit.StreamFilter{
		Since: q.Get("since"),
		Until: q.Get("until"),
		Actor: strings.TrimSpace(q.Get("actor")),
	}
	for _, key := range []string{"since", "until", "format", "actor", "method", "status"} {
		if len(q[key]) > 1 {
			return f, fmt.Errorf("audit export parameter %s may only be supplied once", key)
		}
	}
	if err := f.ValidateTimeBounds(); err != nil {
		return f, err
	}

	if m := strings.ToUpper(strings.TrimSpace(q.Get("method"))); m != "" {
		if !exportMethods[m] {
			return f, fmt.Errorf("unsupported method filter %q", m)
		}
		f.Method = m
	}

	// A status *class* ("2xx") rather than a code: the dashboard groups by
	// class, and an exact code is already reachable via the JSON export.
	switch s := strings.ToLower(strings.TrimSpace(q.Get("status"))); s {
	case "":
	case "2xx":
		f.StatusMin, f.StatusMax = 200, 299
	case "4xx":
		f.StatusMin, f.StatusMax = 400, 499
	case "5xx":
		f.StatusMin, f.StatusMax = 500, 599
	default:
		return f, fmt.Errorf("status must be one of 2xx, 4xx, 5xx (got %q)", s)
	}
	return f, nil
}
