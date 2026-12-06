// SPDX-License-Identifier: GPL-3.0-or-later
package workbench

import "net/http"

func (m *Manager) routableHTTP(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/routable/interfaces", func(w http.ResponseWriter, r *http.Request) {
		interfaces, err := routableInterfaces()
		respond(w, interfaces, err)
	})
	mux.HandleFunc("GET /api/devices/{id}/routable-streams", func(w http.ResponseWriter, r *http.Request) {
		d, err := m.get(r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		streams := []RoutableStream{}
		for _, stream := range d.routableStreams() {
			streams = append(streams, stream.RoutableStream)
		}
		writeJSON(w, http.StatusOK, streams)
	})
	mux.HandleFunc("GET /api/routable/routes", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, m.RoutableRoutes())
	})
	mux.HandleFunc("POST /api/devices/{id}/routable-routes", func(w http.ResponseWriter, r *http.Request) {
		var opt RoutableOptions
		if !decode(w, r, &opt) {
			return
		}
		route, err := m.StartRoutable(r.Context(), r.PathValue("id"), opt)
		respond(w, route, err)
	})
	mux.HandleFunc("DELETE /api/routable/routes/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"ok": true}, m.StopRoutable(r.PathValue("id")))
	})
}
