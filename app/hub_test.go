package main

import (
	"encoding/json"
	"testing"
	"time"

	"app/analyzer"
)

func TestStateHubSnapshotAndBroadcast(t *testing.T) {
	hub := NewStateHub()

	sJSON, pJSON := hub.Snapshot()
	if len(sJSON) != 0 || len(pJSON) != 0 {
		t.Fatalf("expected empty initial snapshot, got state=%d pred=%d", len(sJSON), len(pJSON))
	}

	ch, unsub := hub.Subscribe()
	if hub.SubscriberCount() != 1 {
		t.Fatalf("expected 1 subscriber, got %d", hub.SubscriberCount())
	}

	state := &LiveState{
		Seed: "IMMOLATE",
		Ante: 2,
		Deck: "Red Deck",
	}
	hub.UpdateState(state)

	select {
	case ev := <-ch:
		if ev.Type != "state" {
			t.Fatalf("expected state event, got %q", ev.Type)
		}
		var got LiveState
		if err := json.Unmarshal(ev.Data, &got); err != nil {
			t.Fatalf("unmarshal broadcast state: %v", err)
		}
		if got.Seed != "IMMOLATE" || got.Ante != 2 {
			t.Fatalf("unexpected broadcast state: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for state event")
	}

	pred := &analyzer.PredictionResult{
		Seed:        "IMMOLATE",
		CurrentAnte: 2,
	}
	hub.UpdatePrediction(pred)

	select {
	case ev := <-ch:
		if ev.Type != "prediction" {
			t.Fatalf("expected prediction event, got %q", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for prediction event")
	}

	sJSON, pJSON = hub.Snapshot()
	if len(sJSON) == 0 || len(pJSON) == 0 {
		t.Fatal("expected populated snapshots after updates")
	}
	if hub.LatestState() == nil || hub.LatestState().Seed != "IMMOLATE" {
		t.Fatalf("unexpected LatestState: %+v", hub.LatestState())
	}

	unsub()
	unsub() // idempotent
	if hub.SubscriberCount() != 0 {
		t.Fatalf("expected 0 subscribers after unsubscribe, got %d", hub.SubscriberCount())
	}
}

func TestStateHubNonBlockingSlowSubscriber(t *testing.T) {
	hub := NewStateHub()
	ch, unsub := hub.Subscribe()
	defer unsub()

	// Flood beyond the channel buffer (16) without reading.
	for i := 1; i <= 30; i++ {
		hub.UpdateState(&LiveState{Seed: "SEED", Ante: i})
	}

	var last LiveState
	for len(ch) > 0 {
		ev := <-ch
		if err := json.Unmarshal(ev.Data, &last); err != nil {
			t.Fatalf("unmarshal event: %v", err)
		}
	}
	if last.Ante != 30 {
		t.Fatalf("expected latest ante 30 to survive backpressure, got %d", last.Ante)
	}
}
