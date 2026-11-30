package controllers

import (
	"github.com/casdoor/casdoor/object"
	"testing"
)

func TestBusinessApiPrincipalIsolation(t *testing.T) {
	app := &object.Application{Owner: "admin", Name: "service", Organization: "org"}
	admin := &object.User{Owner: "org", Name: "admin", IsAdmin: true}
	for _, test := range []struct {
		name, id, owner, application string
		user                         *object.User
		app                          *object.Application
		grants, want                 bool
	}{
		{"anonymous", "", "org", "service", nil, nil, false, false},
		{"app sync", "app/service", "org", "service", nil, app, false, true},
		{"app cannot grant", "app/service", "org", "service", nil, app, true, false},
		{"other app", "app/service", "org", "other", nil, app, false, false},
		{"other organization", "app/service", "other", "service", nil, app, false, false},
		{"dynamic app", "app-dcr/service", "org", "service", nil, app, false, false},
		{"org admin", "org/admin", "org", "service", admin, nil, true, true},
		{"org admin cross tenant", "org/admin", "other", "service", admin, nil, true, false},
		{"ordinary user", "org/alice", "org", "service", &object.User{Owner: "org", Name: "alice"}, nil, true, false},
		{"disabled admin", "org/admin", "org", "service", &object.User{Owner: "org", Name: "admin", IsAdmin: true, IsForbidden: true}, nil, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := canAccessBusinessApi(test.id, test.user, test.app, test.owner, test.application, test.grants); got != test.want {
				t.Fatalf("access = %v, want %v", got, test.want)
			}
		})
	}
}
