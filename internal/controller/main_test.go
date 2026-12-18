package controller

import (
	"os"
	"testing"
)

// TestMain allows any plain-http endpoint because the fake OpenObserve servers are httptest servers.
func TestMain(m *testing.M) {
	_ = os.Setenv("O2_ALLOW_INSECURE_ENDPOINTS", "true")
	_ = os.Setenv("O2_ALLOW_ANY_ENDPOINT", "true")
	os.Exit(m.Run())
}
