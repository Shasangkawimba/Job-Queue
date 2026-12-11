package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Shasangkawimba/Job-Queue/internal/handlers"
	"github.com/Shasangkawimba/Job-Queue/internal/store"
	"github.com/Shasangkawimba/Job-Queue/internal/worker"
)

func TestEchoHandlerValidPayload(t *testing.T) {
	job := store.Job{ID: 1, Kind: "echo", Payload: json.RawMessage(`{"message":"halo"}`)}
	if err := handlers.EchoHandler(context.Background(), job); err != nil {
		t.Fatalf("EchoHandler: %v", err)
	}
}

func TestEchoHandlerInvalidPayloadIsPermanent(t *testing.T) {
	job := store.Job{ID: 1, Kind: "echo", Payload: json.RawMessage(`{rusak`)}
	err := handlers.EchoHandler(context.Background(), job)
	var perm *worker.PermanentError
	if !errors.As(err, &perm) {
		t.Fatalf("payload rusak harus PermanentError (langsung dead, tanpa retry), dapat: %v", err)
	}
}

func TestRegisterBuiltinsDuplicateFails(t *testing.T) {
	reg := worker.NewRegistry()
	if err := handlers.RegisterBuiltins(reg); err != nil {
		t.Fatalf("registrasi pertama: %v", err)
	}
	if err := handlers.RegisterBuiltins(reg); err == nil {
		t.Fatal("registrasi kedua untuk kind yang sama harus error")
	}
}
