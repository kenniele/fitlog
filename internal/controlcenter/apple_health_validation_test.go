package controlcenter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"fitlog/internal/applehealth"
)

func TestAppleHealthInvalidMeasurementIdentifiesField(t *testing.T) {
	handler := NewHandler(nil, 42, "", time.UTC, WithAppleHealth(applehealth.NewStore(nil)))
	for _, test := range []struct{ field, body string }{
		{"date", `{"date":"","metric":"resting_heart_rate_bpm","value":56}`},
		{"metric", `{"date":"2026-12-03","metric":"other","value":56}`},
		{"value", `{"date":"2026-12-03","metric":"respiratory_rate","value":0}`},
	} {
		t.Run(test.field, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/apple-health/sync", strings.NewReader(test.body))
			r.Header.Set("Authorization", "Bearer test-device")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			require.Equal(t, http.StatusUnprocessableEntity, w.Code)
			var result struct {
				Error struct {
					Code   string
					Fields map[string]string
				}
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			require.Equal(t, "invalid_measurement", result.Error.Code)
			require.NotEmpty(t, result.Error.Fields[test.field], "422 %s", w.Body.String())
		})
	}
}
