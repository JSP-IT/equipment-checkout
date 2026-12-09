package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/store"
)

func TestPasswordHashing(t *testing.T) {
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected format %q", hash)
	}
	if !CheckPassword(hash, "correct horse battery") {
		t.Fatal("the right password was rejected")
	}
	if CheckPassword(hash, "correct horse batterY") {
		t.Fatal("a wrong password was accepted")
	}
	other, _ := HashPassword("correct horse battery")
	if other == hash {
		t.Fatal("hashes must be salted")
	}
	for _, bad := range []string{"", "plain", "$argon2id$v=19$m=999999999,t=2,p=1$AAAA$AAAA", "$bcrypt$x$y$z$w"} {
		if CheckPassword(bad, "x") {
			t.Errorf("malformed hash %q accepted", bad)
		}
	}
	if CheckUnknownUser("anything") {
		t.Fatal("unknown users never sign in")
	}
}

func TestValidatePassword(t *testing.T) {
	if ValidatePassword("short") != ErrPasswordTooShort {
		t.Error("short password accepted")
	}
	if ValidatePassword("äöåäöåäöåä") != nil {
		t.Error("10 characters (not bytes) is enough")
	}
	if ValidatePassword(strings.Repeat("x", 201)) != ErrPasswordTooLong {
		t.Error("long password accepted")
	}
}

func TestThrottle(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	th := NewThrottle(3, 15*time.Minute)
	th.Now = func() time.Time { return now }
	for range 3 {
		if th.Blocked("10.0.0.1", "a@example.com") {
			t.Fatal("blocked too early")
		}
		th.Fail("10.0.0.1", "a@example.com")
	}
	if !th.Blocked("10.0.0.1") || !th.Blocked("A@EXAMPLE.COM") {
		t.Fatal("not blocked after 3 failures (keys are case-insensitive)")
	}
	if th.Blocked("10.0.0.2", "b@example.com") {
		t.Fatal("other keys must not be blocked")
	}
	now = now.Add(15 * time.Minute)
	if th.Blocked("10.0.0.1", "a@example.com") {
		t.Fatal("still blocked after the window")
	}
	th.Fail("10.0.0.1")
	th.Reset("10.0.0.1")
	if len(th.failures) != 0 {
		t.Fatal("reset should forget the key")
	}
}

func TestPermissions(t *testing.T) {
	admin := store.User{ID: 1, Role: store.RoleAdmin, Active: true}
	user := store.User{ID: 2, Role: store.RoleUser, Active: true}
	inactiveAdmin := store.User{ID: 3, Role: store.RoleAdmin, Active: false}
	inactiveUser := store.User{ID: 4, Role: store.RoleUser, Active: false}
	unknown := store.User{ID: 5, Role: "viewer", Active: true}
	cases := []struct {
		name string
		got  bool
		want bool
	}{
		{"user lends", CanLend(user), true},
		{"admin lends", CanLend(admin), true},
		{"inactive user does not lend", CanLend(inactiveUser), false},
		{"unknown role does not lend", CanLend(unknown), false},
		{"user does not manage equipment", CanManageEquipment(user), false},
		{"admin manages equipment", CanManageEquipment(admin), true},
		{"inactive admin manages nothing", CanManageEquipment(inactiveAdmin), false},
		{"user does not remove borrowers", CanRemoveBorrowers(user), false},
		{"admin removes borrowers", CanRemoveBorrowers(admin), true},
		{"user does not export personal data", CanExportPersonalData(user), false},
		{"admin exports personal data", CanExportPersonalData(admin), true},
		{"user does not import", CanImport(user), false},
		{"admin imports", CanImport(admin), true},
		{"user does not manage users", CanManageUsers(user), false},
		{"admin manages users", CanManageUsers(admin), true},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %v", c.name, c.got)
		}
	}
}
