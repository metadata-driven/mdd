package tests

import (
	"testing"

	"github.com/metadata-driven/mdd"
)

type comparisonID uint64

func TestObjectIs(t *testing.T) {
	app := NewApp()
	t.Cleanup(func() { _ = app.Close() })

	var alice *User
	var aliceID uint64
	err := app.Execute(nil, func(ctx *Context) {
		alice = ctx.Users().Add().SetLogin("alice")
		aliceID = alice.ID()
		bob := ctx.Users().Add().SetLogin("bob")
		bobID := bob.ID()

		assertEqual(t, alice.Is(alice), true)
		assertEqual(t, alice.Is(ctx.Users().Get(aliceID)), true)
		assertEqual(t, alice.Is(bob), false)
		assertEqual(t, alice.Is(bob, bobID, aliceID), true)
		assertEqual(t, alice.Is(comparisonID(aliceID)), true)
		assertEqual(t, alice.Is(nil, 0, -1, "alice", []int{1}, map[string]int{"id": 1}), false)
		assertEqual(t, mdd.Is(alice, bob, alice), true)

		assertEqual(t, alice.Is(ctx.Orders().Get(aliceID)), false)

		assertEqual(t, ctx.Users().Get(ctx.UserSuperAdmin().ID()).Is(ctx.UserSuperAdmin()), true)
		assertEqual(t, alice.Is(ctx.UserSuperAdmin()), false)
	})
	if err != nil {
		t.Fatal(err)
	}

	err = app.Execute(nil, func(ctx *Context) {
		assertEqual(t, alice.Is(ctx.Users().Get(aliceID)), true)
	})
	if err != nil {
		t.Fatal(err)
	}

	otherApp := NewApp()
	t.Cleanup(func() { _ = otherApp.Close() })
	err = otherApp.Execute(nil, func(ctx *Context) {
		assertEqual(t, alice.Is(ctx.Users().Get(aliceID)), false)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEnumEquality(t *testing.T) {
	app := NewApp()
	t.Cleanup(func() { _ = app.Close() })

	err := app.Execute(nil, func(ctx *Context) {
		user := ctx.Users().Add().SetLogin("alice").SetType(Enums.User.Type.Admin)
		kind := user.Type()

		assertEqual(t, kind == Enums.User.Type.Admin, true)
		assertEqual(t, kind == Enums.User.Type.Guest, false)
		assertEqual(t, kind == Enums.Order.Status.Draft, false)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestIsNil(t *testing.T) {
	var user *User
	var object mdd.Object

	app := NewApp()
	t.Cleanup(func() { _ = app.Close() })
	err := app.Execute(nil, func(ctx *Context) {
		assertEqual(t, mdd.Is(user, ctx.UserSuperAdmin()), false)
		assertEqual(t, mdd.Is(object, 1), false)
		assertEqual(t, mdd.Is(ctx.UserSuperAdmin(), user), false)
	})
	if err != nil {
		t.Fatal(err)
	}
}
