package controlcenter

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"fitlog/internal/applehealth"
)

func WithAppleHealth(store *applehealth.Store) ServiceOption {
	return func(s *Service) { s.appleHealth = store }
}

func (h *apiHandler) appleHealthLink(w http.ResponseWriter, r *http.Request) {
	if h.service.appleHealth == nil {
		writeServiceError(w, ErrDisabled)
		return
	}
	path, err := h.service.appleHealth.IssueLink(r.Context(), h.service.ownerID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeData(w, http.StatusOK, map[string]string{"path": path})
}

// A device key only permits uploads. Setup keys authorize connection management.
// Neither flow uses the dashboard cookie or accepts an owner ID from the caller.
func (h *apiHandler) registerAppleHealth(router chi.Router) {
	router.Route("/apple-health", func(r chi.Router) {
		r.Get("/status", h.withAppleKey(func(_ http.ResponseWriter, r *http.Request, key string) (any, error) {
			return h.service.appleHealth.Status(r.Context(), key)
		}))
		r.Post("/connect", h.withAppleKey(func(_ http.ResponseWriter, r *http.Request, key string) (any, error) {
			key, err := h.service.appleHealth.Connect(r.Context(), key)
			return map[string]string{"token": key}, err
		}))
		r.Delete("/connection", h.withAppleKey(func(_ http.ResponseWriter, r *http.Request, key string) (any, error) {
			return nil, h.service.appleHealth.Disconnect(r.Context(), key)
		}))
		r.Post("/sync", h.withAppleKey(func(w http.ResponseWriter, r *http.Request, key string) (any, error) {
			var sample applehealth.Reading
			if err := decodeJSONWithLimit(w, r, &sample, 4096); err != nil {
				return nil, err
			}
			return map[string]bool{"saved": true}, h.service.appleHealth.Save(r.Context(), key, sample)
		}))
	})
}

func (h *apiHandler) withAppleKey(f func(http.ResponseWriter, *http.Request, string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		var result any
		var err error
		switch {
		case !ok || !strings.EqualFold(scheme, "Bearer") || key == "" || len(key) > 128:
			err = applehealth.ErrCredential
		case h.service.appleHealth == nil:
			err = ErrDisabled
		default:
			result, err = f(w, r, key)
		}
		var invalidRequest *requestError
		var measurement *applehealth.InvalidMeasurement
		switch {
		case errors.Is(err, applehealth.ErrCredential):
			writeAPIError(w, http.StatusUnauthorized, "invalid_credential", "Ключ недействителен или срок его действия истёк.", nil)
		case errors.As(err, &measurement):
			writeAPIError(w, http.StatusUnprocessableEntity, "invalid_measurement", measurement.Message, map[string]string{measurement.Field: measurement.Message})
		case errors.As(err, &invalidRequest):
			writeRequestError(w, err)
		case err != nil:
			writeServiceError(w, err)
		case result == nil:
			w.WriteHeader(http.StatusNoContent)
		default:
			writeData(w, http.StatusOK, result)
		}
	}
}
