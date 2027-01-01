package admin

import (
	"context"
	"net/http"
	"strings"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/uploads"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/catalog"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
)

// Uploading from the dashboard: a pro's game, which belongs to no site
// account, so it cannot come through the site's Upload button - that makes a
// demo private to the Steam account that sent it. Here an admin declares it
// as the upload starts (who sees it, what it was), and it goes through the
// same queue and worker as any upload. The file never passes through here:
// the browser PUTs it to R2 with the URL this hands out (uploads package).

// UploadRow is one of an admin's uploads, with - once it is processed - the
// pros the catalogue found in its roster: whose pages it is on.
type UploadRow struct {
	uploads.Upload
	// Slugs from the pro catalogue; empty when none was found. Absent until
	// the demo is ready, or when this server has no catalogue to match.
	Pros []string `json:"pros,omitempty"`
}

// uploadStart is what the dashboard sends to start an upload: the file, and
// the declaration. Visibility defaults to pros, which is what this is for.
type uploadStart struct {
	uploads.Request
	Visibility string `json:"visibility"`
	Owner      string `json:"owner"`
	Kind       string `json:"kind"`
	Event      string `json:"event"`
	Date       string `json:"date"`
	Title      string `json:"title"`
}

func (u uploadStart) demo() catalog.Demo {
	v := strings.TrimSpace(u.Visibility)
	if v == "" {
		v = "pros"
	}
	return catalog.Demo{
		Visibility: v,
		Owner:      strings.TrimSpace(u.Owner),
		Kind:       strings.TrimSpace(u.Kind),
		Event:      strings.TrimSpace(u.Event),
		Date:       strings.TrimSpace(u.Date),
		Title:      strings.TrimSpace(u.Title),
	}
}

// listUploads is the signed-in admin's recent uploads, and what the upload
// box needs to know: whether this server can take one, the size limit, and
// whether a worker is running to process it.
func (s *Service) listUploads(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	if s.Uploads == nil {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false, "uploads": []UploadRow{}})
		return
	}
	list, err := s.Uploads.List(r.Context(), uploads.Uploader{Admin: by.Email})
	if err != nil {
		s.fail(w, "uploads", err)
		return
	}
	rows := make([]UploadRow, len(list))
	for i, u := range list {
		rows[i] = UploadRow{Upload: u}
		if u.Status == "ready" && s.Pros != nil {
			rows[i].Pros = s.Pros.In(u.IDs)
		}
	}
	body := map[string]any{
		"configured": s.Uploads.Store != nil,
		"maxBytes":   s.Uploads.Cfg.MaxBytes,
		"uploads":    rows,
		// Without a catalogue nothing can be matched, and the page should not
		// read an empty list as "no pro in this game".
		"matchesPros": s.Pros != nil,
	}
	if online, err := s.Uploads.Online(r.Context()); err != nil {
		s.Log.Warn("admin: worker status", "err", err)
	} else {
		body["processing"] = map[string]bool{"online": online}
	}
	writeJSON(w, http.StatusOK, body)
}

// startUpload checks the file and the declaration and hands out where to PUT
// the file. The audit entry is written with the demo's row, so an upload is
// never in the catalogue without the record of who declared it what.
func (s *Service) startUpload(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	if s.Uploads == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "uploads are not configured on this server"})
		return
	}
	var req uploadStart
	if err := readBody(w, r, &req); err != nil {
		s.fail(w, "upload", err)
		return
	}
	d := req.demo()
	audit := func(ctx context.Context, q iam.Querier, u uploads.Upload) error {
		return iam.Audit(ctx, q, by, "demo.upload", u.Name, map[string]any{
			"filename": req.Filename, "size": req.Size, "sha256": req.SHA256,
			"visibility": d.Visibility, "owner": d.Owner, "kind": d.Kind,
			"event": d.Event, "date": d.Date, "title": d.Title,
		})
	}
	ticket, err := s.Uploads.StartDeclared(r.Context(), by.Email, req.Request, d, audit)
	if err != nil {
		s.fail(w, "upload", err)
		return
	}
	status := http.StatusCreated
	if ticket.Duplicate || ticket.URL == "" {
		status = http.StatusOK
	}
	s.Log.Info("admin upload started", "by", by.Email, "demo", ticket.Upload.Name, "duplicate", ticket.Duplicate, "bytes", req.Size)
	writeJSON(w, status, ticket)
}

// completeUpload is the browser saying the PUT finished: the file is checked
// and the demo queued. Only the admin who started it can say so.
func (s *Service) completeUpload(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	if s.Uploads == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "uploads are not configured on this server"})
		return
	}
	u, err := s.Uploads.Complete(r.Context(), uploads.Uploader{Admin: by.Email}, r.PathValue("id"))
	if err != nil {
		s.fail(w, "upload", err)
		return
	}
	s.Log.Info("admin upload queued", "by", by.Email, "demo", u.Name)
	writeJSON(w, http.StatusOK, UploadRow{Upload: u})
}
