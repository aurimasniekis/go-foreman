package demo_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/demo"
)

func TestSeed(t *testing.T) {
	s := apptest.New(t)
	seeded, err := demo.Seed(t.Context(), s.App)
	if err != nil || !seeded {
		t.Fatalf("seeded %v: %v", seeded, err)
	}
	if again, err := demo.Seed(t.Context(), s.App); err != nil || again {
		t.Errorf("second seed: %v, %v", again, err)
	}
	tasks, err := s.Tasks.List(t.Context())
	if err != nil || len(tasks) != len(demo.Tasks()) {
		t.Errorf("%d tasks, %v", len(tasks), err)
	}
	for _, u := range demo.Users {
		s.SignIn(u.Username, demo.Password).Want(http.StatusOK, http.MethodGet, "/api/v1/auth/me", nil, nil)
	}
}
