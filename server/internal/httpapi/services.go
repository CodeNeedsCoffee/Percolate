package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/auth"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/config"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/openlibrary"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/plugin"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/store"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/update"
	"github.com/CodeNeedsCoffee/Percolate/server/internal/worker"
)

// services are the parts that reach outside the server. Each is nil when switched off.
type services struct {
	config  config.Config
	worker  *worker.Worker
	books   *openlibrary.Client
	updates *update.Checker
}

func (a *api) serviceRoutes(mux *http.ServeMux, c config.Config, bg *worker.Worker) {
	a.services = services{config: c, worker: bg}
	if !c.LookupOff {
		a.services.books = openlibrary.New(Version, c.Contact)
	}
	if c.UpdateRepo != "" {
		a.services.updates = update.New(c.UpdateRepo, Version)
	}
	a.readerRoutes(mux)
	mux.HandleFunc("GET /api/v1/features", a.member(a.features))
	mux.HandleFunc("GET /api/v1/books/{id}/lookup", a.member(a.lookup))
	mux.HandleFunc("GET /api/v1/lookup", a.member(a.lookupTitle))
	mux.HandleFunc("GET /api/v1/lookup/covers/{cover}", a.member(a.lookupCover))
	mux.HandleFunc("PUT /api/v1/books/{id}/cover", a.member(a.setPaperCover))
	mux.HandleFunc("GET /api/v1/lookup/works/{work}", a.member(a.lookupWork))
	a.browseRoutes(mux)
	mux.HandleFunc("GET /api/v1/service/wishes", a.service(plugin.Wishes, a.openWishes))
	mux.HandleFunc("PUT /api/v1/service/books/{key}/{path...}", a.service(plugin.Books, a.sendBookFile))
	mux.HandleFunc("POST /api/v1/service/books/{key}", a.service(plugin.Books, a.takeBook))
	mux.HandleFunc("PUT /api/v1/books/{id}/details", a.member(a.setDetails))
	mux.HandleFunc("POST /api/v1/files/{id}/convert", a.member(a.convertFile))
	mux.HandleFunc("GET /api/v1/admin/update", a.admin(a.checkUpdate))
	mux.HandleFunc("GET /api/v1/admin/plugins", a.admin(a.listPlugins))
	mux.HandleFunc("PUT /api/v1/admin/plugins/{slug}", a.admin(a.approvePlugin))
	mux.HandleFunc("GET /api/v1/admin/plugin-catalog", a.admin(a.pluginCatalog))
	mux.HandleFunc("POST /api/v1/admin/plugin-catalog/{slug}", a.admin(a.installPlugin))
	mux.HandleFunc("POST /api/v1/admin/plugins/{slug}/run", a.admin(a.runImporter))
}

// features tells an app what this server can do, so it only offers what will work.
func (a *api) features(w http.ResponseWriter, r *http.Request, u auth.User) {
	c := a.services.config
	kindle := map[string]any{"available": c.SMTP.On()}
	if c.SMTP.On() {
		// people add this to Amazon's approved senders
		kindle["from_address"], kindle["max_mb"] = c.SMTP.From, c.KindleMaxMB
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kindle":   kindle,
		"push":     c.Firebase != "",
		"koreader": map[string]string{"server_path": koreaderPath},
		"lookup":   a.services.books != nil,
		"convert":  a.services.worker != nil,
		// invite messages can link to <server>/invite#CODE
		"invite_page": true,
		// members can keep their own printed copies
		"paper": true,
		// books from elsewhere can be looked through and wished for
		"browse": a.mayBrowse(r.Context(), u),
	})
}

// lookup searches book detail sources. Nothing is changed until someone picks a result.
func (a *api) lookup(w http.ResponseWriter, r *http.Request, u auth.User) {
	d, err := a.store.EditableBook(r.Context(), u, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	q := r.URL.Query()
	if q.Get("title") != "" || q.Get("isbn") != "" {
		d = store.Details{Title: q.Get("title"), Author: q.Get("author"), ISBN: q.Get("isbn")}
	}
	if len(d.Title) > 500 || len(d.Author) > 200 {
		writeError(w, store.ErrInvalid)
		return
	}
	results, problems := []openlibrary.Book{}, []string{}
	if a.services.books != nil {
		found, err := a.services.books.Search(r.Context(), d.ISBN, d.Title, d.Author)
		if err != nil {
			slog.Warn("lookup failed", "error", err)
			problems = append(problems, "Open Library couldn't be asked just now")
		}
		results = append(results, found...)
	}
	more, errs := a.pluginLookup(r.Context(), d)
	writeJSON(w, http.StatusOK, map[string]any{"results": append(results, more...), "problems": append(problems, errs...)})
}

func (a *api) pluginLookup(ctx context.Context, d store.Details) (books []openlibrary.Book, problems []string) {
	if a.services.worker == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	plugins, err := a.services.worker.Approved(ctx, "metadata")
	if err != nil {
		slog.Warn("lookup plugins", "error", err)
		return nil, nil
	}
	for _, p := range plugins {
		var out struct{ Books []openlibrary.Book }
		in := map[string]string{"event": "lookup", "title": d.Title, "author": d.Author, "isbn": d.ISBN}
		if err := a.services.worker.RunPlugin(ctx, p, in, &out); err != nil {
			slog.Warn("lookup plugin failed", "error", err)
			problems = append(problems, p.Name+" couldn't be asked")
			continue
		}
		for _, b := range out.Books[:min(len(out.Books), 5)] {
			b.Source = p.Slug
			books = append(books, b)
		}
	}
	return books, problems
}

// lookupWork fetches one result's description.
func (a *api) lookupWork(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if a.services.books == nil || !openlibrary.IsWork(r.PathValue("work")) {
		writeError(w, store.ErrNotFound)
		return
	}
	text, err := a.services.books.Description(r.Context(), r.PathValue("work"))
	if err != nil {
		slog.Warn("lookup failed", "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Open Library couldn't be asked just now"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"description": text})
}

func (a *api) setDetails(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct {
		Title       string   `json:"title"`
		Subtitle    string   `json:"subtitle"`
		Description string   `json:"description"`
		ISBN        string   `json:"isbn"`
		Work        string   `json:"openlibrary_work"`
		Authors     []string `json:"authors"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if _, err := a.store.EditableBook(r.Context(), u, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	n := store.NewDetails{Title: strings.TrimSpace(in.Title), Subtitle: strings.TrimSpace(in.Subtitle),
		Description: strings.TrimSpace(in.Description), Work: in.Work}
	valid := len(n.Title) <= 500 && len(n.Subtitle) <= 500 && len(n.Description) <= 20000 && len(in.Authors) <= 20 &&
		(n.Work == "" || openlibrary.IsWork(n.Work))
	if in.ISBN != "" {
		n.ISBN = openlibrary.ISBN(in.ISBN)
		valid = valid && n.ISBN != ""
	}
	for _, name := range in.Authors {
		if name = strings.TrimSpace(name); name != "" && len(name) <= 200 {
			n.Authors = append(n.Authors, name)
		} else {
			valid = false
		}
	}
	if !valid {
		writeError(w, store.ErrInvalid)
		return
	}
	if err := a.store.SetDetails(r.Context(), u, r.PathValue("id"), n); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

// convertFile makes a comic readable now instead of tonight. Anyone who may read it may ask.
func (a *api) convertFile(w http.ResponseWriter, r *http.Request, u auth.User) {
	f, err := a.store.ReadableFile(r.Context(), u, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if f.Mime != fileTypes[".cbr"].mime {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
		return
	}
	if a.services.worker == nil {
		unavailable(w)
		return
	}
	if key := "convert:" + f.ID; a.busy.take(key) {
		bg := a.services.worker
		go func() {
			defer a.busy.release(key)
			ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
			defer cancel()
			if err := bg.Convert(ctx, f.ID); err != nil {
				slog.Warn("conversion failed", "file", f.ID, "error", err)
			}
		}()
	}
	// the app watches the file's type, which changes when it is done
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "converting"})
}

func (a *api) checkUpdate(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if a.services.updates == nil {
		unavailable(w)
		return
	}
	s, err := a.services.updates.Check(r.Context())
	if err != nil {
		slog.Warn("update check", "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "couldn't check for updates just now"})
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (a *api) listPlugins(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if a.services.worker == nil || a.services.config.PluginDir == "" {
		unavailable(w)
		return
	}
	// so one just put in the folder shows without waiting
	if err := a.services.worker.Register(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	list, err := a.store.PluginList(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plugins": list, "confined": plugin.Confined()})
}

// catalog reads the host's chosen list, or says why there is none.
func (a *api) catalog(w http.ResponseWriter, r *http.Request) ([]plugin.Entry, bool) {
	if a.services.worker == nil || a.services.config.PluginDir == "" || a.services.config.PluginCatalog == "" {
		unavailable(w)
		return nil, false
	}
	entries, err := plugin.Catalog(r.Context(), a.services.config.PluginCatalog)
	if err != nil {
		slog.Warn("plugin catalog", "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "couldn't read the plugin catalog"})
		return nil, false
	}
	return entries, true
}

func (a *api) pluginCatalog(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if entries, ok := a.catalog(w, r); ok {
		writeJSON(w, http.StatusOK, map[string]any{"plugins": entries})
	}
}

// installPlugin downloads a plugin from the catalog. It still needs approval before it runs.
func (a *api) installPlugin(w http.ResponseWriter, r *http.Request, u auth.User) {
	entries, ok := a.catalog(w, r)
	if !ok {
		return
	}
	for _, e := range entries {
		if e.Slug != r.PathValue("slug") {
			continue
		}
		if err := plugin.Install(r.Context(), a.services.config.PluginDir, e); err != nil {
			slog.Warn("plugin install", "plugin", e.Slug, "error", err)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "couldn't install it: " + err.Error()})
			return
		}
		if err := a.services.worker.Register(r.Context()); err != nil {
			writeError(w, err)
			return
		}
		if err := a.store.Note(r.Context(), u, "plugin.installed "+e.Slug+" "+e.Version, u.ID); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"status": "installed"})
		return
	}
	writeError(w, store.ErrNotFound)
}

func (a *api) approvePlugin(w http.ResponseWriter, r *http.Request, u auth.User) {
	var in struct {
		Approved bool   `json:"approved"`
		Digest   string `json:"code_sha256"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Approved {
		scopes, err := a.store.PluginScopes(r.Context(), r.PathValue("slug"))
		if err == nil && len(scopes) > 0 {
			err = a.store.RequireRoot(r.Context(), u)
		}
		if err != nil {
			writeError(w, err)
			return
		}
	}
	if err := a.store.ApprovePlugin(r.Context(), r.PathValue("slug"), in.Digest, in.Approved); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (a *api) runImporter(w http.ResponseWriter, r *http.Request, u auth.User) {
	if a.services.worker == nil {
		unavailable(w)
		return
	}
	plugins, err := a.services.worker.Approved(r.Context(), "import")
	if err != nil {
		writeError(w, err)
		return
	}
	for _, p := range plugins {
		if p.Slug == r.PathValue("slug") {
			if err := a.store.QueueImport(r.Context(), p.Slug, u.ID); err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
			return
		}
	}
	writeError(w, store.ErrNotFound)
}
