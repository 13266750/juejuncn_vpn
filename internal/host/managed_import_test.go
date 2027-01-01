package host

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/importer"
)

func TestManagedSourceIdentityAndSelection(t *testing.T) {
	h := newManagedHarness(t)
	first, second := managedInput("one"), managedInput("two")
	first.Data = bytes.Join([][]byte{first.Data, managedLink("other", "same"), managedLink("one", "duplicate")}, []byte("\n"))
	second.Data = managedLink("one", "same")
	c := h.current()
	out, p := h.PreviewImport(t.Context(), c, first, second)
	assertManaged(t, p, "")
	checkManagedSafe(t, out)
	nodes := out.Profile.Nodes
	if len(nodes) != 3 || nodes[0].ID == nodes[1].ID || nodes[0].ID == nodes[2].ID ||
		out.Changes[0].Duplicates != 1 || len(out.Profile.Groups) != 1 {
		t.Fatal("unexpected identity merge")
	}
	out.Profile.Groups[0].Members[0] = "modified"
	assertManaged(t, h.CommitImport(t.Context(), c, out.ID), "")
	assertManaged(t, h.CommitImport(t.Context(), c, out.ID), "revision_conflict")
	assertManaged(t, h.CommitImport(t.Context(), h.current(), out.ID), "preview_expired")
	h.opts.Fetch = func(_ context.Context, src catalog.Source) ([]byte, error) {
		if src.Alias == "one" {
			return bytes.Join([][]byte{managedLink("other", "same"), managedLink("one", "renamed")}, []byte("\n")), nil
		}
		return second.Data, nil
	}
	v, p := h.PreviewUpdate(t.Context(), h.current(), out.Profile.ID)
	assertManaged(t, p, "")
	if v.Profile.Nodes[1].ID != nodes[0].ID || v.Profile.Groups[0].Selected != nodes[0].ID ||
		v.Profile.Nodes[2].ID != nodes[2].ID || v.Changes[0].Kept != 2 {
		t.Fatal("source-local identity or selection lost on reorder")
	}
	assertManaged(t, h.CommitImport(t.Context(), h.current(), v.ID), "")
	h.opts.Fetch = func(_ context.Context, src catalog.Source) ([]byte, error) {
		if src.Alias == "one" {
			return managedLink("other", "same"), nil
		}
		return second.Data, nil
	}
	c = h.current()
	_, p = h.PreviewUpdate(t.Context(), c, out.Profile.ID)
	assertManaged(t, p, "invalid_reference")
	if h.current() != c {
		t.Fatal("missing selection changed saved revision")
	}
	assertManaged(t, h.SelectNode(t.Context(), c, out.Profile.ID, v.Profile.Groups[0].ID, nodes[1].ID), "")
	v, p = h.PreviewUpdate(t.Context(), h.current(), out.Profile.ID)
	assertManaged(t, p, "")
	if v.Profile.Groups[0].Selected != nodes[1].ID || v.Changes[0].Removed != 1 {
		t.Fatal("explicit replacement not preserved")
	}
	assertManaged(t, h.CommitImport(t.Context(), h.current(), v.ID), "")
	view, p := h.CatalogView()
	assertManaged(t, p, "")
	checkManagedSafe(t, view)
	if view.Revision != 4 || len(view.Sources) != 2 || len(view.Profiles[0].Nodes) != 2 {
		t.Fatal("multiple sources did not publish one complete revision")
	}
}

func TestManagedUpdateCompetitionAndLateResponse(t *testing.T) {
	h := newManagedHarness(t)
	v := h.save(managedInput("one"), managedInput("two"))
	c := h.current()
	entered, release, returned := make(chan string, 2), make(chan struct{}), make(chan struct{}, 2)
	h.opts.Fetch = func(_ context.Context, src catalog.Source) ([]byte, error) {
		entered <- src.ID
		<-release // intentionally ignores cancellation
		returned <- struct{}{}
		return managedLink(src.Alias, "late"), nil
	}
	done := make(chan Issue, 1)
	go func() {
		_, p := h.PreviewUpdate(t.Context(), c, v.ID)
		done <- p
	}()
	if awaitManaged(t, entered) == awaitManaged(t, entered) {
		t.Fatal("required sources not independently scheduled")
	}
	_, p := h.PreviewUpdate(t.Context(), c, v.ID)
	assertManaged(t, p, "busy")
	assertManaged(t, h.SelectNode(t.Context(), c, v.ID, "", ""), "busy")
	op := h.Snapshot().OperationID
	s, p := h.CancelWait(t.Context(), op)
	assertManaged(t, p, "canceled")
	assertManaged(t, awaitManaged(t, done), "canceled")
	if s.ManagedCursor != c || s.Operation != "" {
		t.Fatal("canceled update changed state")
	}
	h.opts.Fetch = func(_ context.Context, src catalog.Source) ([]byte, error) {
		return managedLink(src.Alias, "current"), nil
	}
	newer, p := h.PreviewUpdate(t.Context(), c, v.ID)
	assertManaged(t, p, "")
	assertManaged(t, h.CommitImport(t.Context(), c, newer.ID), "")
	plan := h.preview("")
	assertManaged(t, h.Start(t.Context(), h.current(), plan.ID), "")
	before := h.Snapshot()
	close(release)
	awaitManaged(t, returned)
	awaitManaged(t, returned)
	_, p = h.CancelWait(t.Context(), op)
	assertManaged(t, p, "stale_generation")
	if before != h.Snapshot() || before.Revision != 2 {
		t.Fatal("late fetch changed the current generation")
	}
	g, _ := h.store.Load()
	if g.Profiles[0].Nodes[0].Alias != "current" {
		t.Fatal("late response overwrote newer graph")
	}
}

func TestManagedUpdateAllOrNothing(t *testing.T) {
	h := newManagedHarness(t)
	one, two := managedInput("one"), managedInput("two")
	v := h.save(one, two)
	c := h.current()
	for _, tc := range []struct {
		err  error
		code string
	}{
		{context.DeadlineExceeded, "source_timeout"}, {errors.New(syntheticMarker), "source_unavailable"},
	} {
		h.opts.Fetch = func(_ context.Context, src catalog.Source) ([]byte, error) {
			if src.Alias == "two" {
				return nil, tc.err
			}
			return managedLink("one", "changed"), nil
		}
		preview, p := h.PreviewUpdate(t.Context(), c, v.ID)
		assertManaged(t, p, tc.code)
		checkManagedSafe(t, p)
		if !p.Retryable || preview.ID != "" || h.current() != c {
			t.Fatal("partial source failure published candidate")
		}
	}
	h.opts.Fetch = func(_ context.Context, src catalog.Source) ([]byte, error) {
		if src.Alias == "one" {
			return []byte("invalid"), nil
		}
		return two.Data, nil
	}
	if _, p := h.PreviewUpdate(t.Context(), c, v.ID); p.Code == "" || h.current() != c {
		t.Fatal("invalid source was accepted")
	}
	for _, other := range []ManagedInput{one, {Options: importer.Options{Format: catalog.Links}, Data: one.Data},
		{Options: importer.Options{Format: catalog.SingBox, Subscription: two.Options.Subscription}, Data: two.Data},
		{Options: importer.Options{Format: catalog.Clash, Subscription: two.Options.Subscription}, Data: []byte(
			"proxies:\n  - {name: other, type: trojan, server: other.example, port: 443, password: synthetic}\nrules:\n  - MATCH,DIRECT\n")}} {
		_, p := h.PreviewImport(t.Context(), c, one, other)
		assertManaged(t, p, "source_conflict")
	}
	if h.current() != c {
		t.Fatal("conflict changed catalog")
	}
}

func TestManagedSingleSourceAndOneShot(t *testing.T) {
	h := newManagedHarness(t)
	first := h.save()
	c := h.current()
	opts := importer.Options{Format: catalog.Links, UpdateProfile: first.ID}
	_, p := h.PreviewImport(t.Context(), c, ManagedInput{Options: opts, Data: managedLink("other", "one")})
	assertManaged(t, p, "invalid_reference")
	same := h.save(ManagedInput{Options: opts, Data: managedLink("one", "renamed")})
	if first.Nodes[0].ID != same.Nodes[0].ID {
		t.Fatal("one-shot reimport lost identity")
	}
	h.opts.Fetch = func(_ context.Context, src catalog.Source) ([]byte, error) {
		return managedLink("two", "name"), nil
	}
	second := managedInput("two")
	second.Data = nil
	v := h.save(second)
	h.opts.Fetch = func(_ context.Context, src catalog.Source) ([]byte, error) {
		return bytes.Replace(managedLink("two", "name"), []byte(syntheticMarker), []byte("replacement"), 1), nil
	}
	_, p = h.PreviewUpdate(t.Context(), h.current(), v.ID)
	assertManaged(t, p, "invalid_reference")
}

func TestManagedSaveCommitBoundary(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		h := newManagedHarness(t)
		c := h.current()
		out, p := h.PreviewImport(t.Context(), c, managedInput("one"))
		assertManaged(t, p, "")
		ctx, cancel := context.WithCancel(t.Context())
		h.store.onSave = cancel
		h.store.uncertain = uncertain
		p = h.CommitImport(ctx, c, out.ID)
		if uncertain {
			assertManaged(t, p, "commit_unconfirmed")
			_, p = h.PreviewApply(t.Context(), h.current(), "")
			assertManaged(t, p, "commit_unconfirmed")
		} else {
			assertManaged(t, p, "")
		}
		if h.current().Revision != 1 {
			t.Fatal("did not reread committed revision")
		}
	}
}
