//go:build integration

package queue_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/kingperseocs/reyperseobet-backend/internal/platform/queue"
)

var discardLogger = slog.New(slog.NewTextHandler(io.Discard, nil))

// runConsumer arranca el consumidor en una goroutine y devuelve una función
// que lo apaga y espera a que termine.
func runConsumer(t *testing.T, c *queue.Consumer) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		c.Run(ctx)
		close(done)
	}()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("el consumidor no se detuvo a tiempo")
		}
	}
}

// waitUntil espera hasta que cond sea verdadera, o falla tras timeout.
func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("se acabó el tiempo esperando la condición")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// queueIsEmpty dice si no queda ningún mensaje visible en la cola.
func queueIsEmpty(t *testing.T, client *sqs.Client, queueURL string) bool {
	t.Helper()
	out, err := client.ReceiveMessage(context.Background(), &sqs.ReceiveMessageInput{
		QueueUrl:        aws.String(queueURL),
		WaitTimeSeconds: 2,
	})
	if err != nil {
		t.Fatalf("ReceiveMessage: %v", err)
	}
	return len(out.Messages) == 0
}

func TestConsumer_ProcesaTodosConVariosWorkers(t *testing.T) {
	client, queueURL := newTestQueue(t)
	ctx := context.Background()
	publisher := queue.NewPublisher(client, queueURL)

	const total = 25
	for i := 1; i <= total; i++ {
		if err := publisher.PublishSettleBet(ctx, fmt.Sprintf("apuesta-%d", i)); err != nil {
			t.Fatalf("publicar: %v", err)
		}
	}

	var (
		mu        sync.Mutex
		processed = make(map[string]bool)
		running   atomic.Int32 // cuántos workers están procesando ahora mismo
		maxSeen   atomic.Int32 // el máximo que llegó a haber a la vez
	)
	handler := func(ctx context.Context, msg queue.SettleBetMessage) error {
		now := running.Add(1)
		defer running.Add(-1)
		for {
			prev := maxSeen.Load()
			if now <= prev || maxSeen.CompareAndSwap(prev, now) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond) // simula el trabajo de SettleBet

		mu.Lock()
		processed[msg.BetID] = true
		mu.Unlock()
		return nil
	}

	const workers = 5
	stop := runConsumer(t, queue.NewConsumer(client, queueURL, workers, handler, discardLogger))
	waitUntil(t, 20*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(processed) == total
	})
	stop()

	if got := maxSeen.Load(); got > workers || got < 2 {
		t.Errorf("hubo %d mensajes procesándose a la vez; se esperaba entre 2 y %d", got, workers)
	}
	if !queueIsEmpty(t, client, queueURL) {
		t.Error("quedaron mensajes en la cola: no se borraron después de procesarlos")
	}
}

func TestConsumer_ErrorSeReintenta(t *testing.T) {
	client, queueURL := newTestQueue(t)
	if err := queue.NewPublisher(client, queueURL).PublishSettleBet(context.Background(), "apuesta-1"); err != nil {
		t.Fatalf("publicar: %v", err)
	}

	var attempts atomic.Int32
	handler := func(ctx context.Context, msg queue.SettleBetMessage) error {
		if attempts.Add(1) == 1 {
			return errors.New("se cayó la base de datos") // el primer intento falla
		}
		return nil
	}

	stop := runConsumer(t, queue.NewConsumer(client, queueURL, 2, handler, discardLogger))
	waitUntil(t, 20*time.Second, func() bool { return attempts.Load() >= 2 })
	stop()

	if got := attempts.Load(); got != 2 {
		t.Errorf("intentos = %d, se esperaban 2 (falla y luego se reintenta)", got)
	}
	if !queueIsEmpty(t, client, queueURL) {
		t.Error("el mensaje debió borrarse después del intento exitoso")
	}
}

func TestConsumer_MensajeInvalidoSeDescarta(t *testing.T) {
	client, queueURL := newTestQueue(t)
	_, err := client.SendMessage(context.Background(), &sqs.SendMessageInput{
		QueueUrl:    aws.String(queueURL),
		MessageBody: aws.String("esto no es JSON"),
	})
	if err != nil {
		t.Fatalf("enviar mensaje inválido: %v", err)
	}

	var called atomic.Bool
	handler := func(ctx context.Context, msg queue.SettleBetMessage) error {
		called.Store(true)
		return nil
	}

	stop := runConsumer(t, queue.NewConsumer(client, queueURL, 1, handler, discardLogger))
	time.Sleep(3 * time.Second) // tiempo de sobra para recibirlo (y para que reaparezca si no se borró)
	stop()

	if called.Load() {
		t.Error("el handler no debía llamarse con un mensaje inválido")
	}
	if !queueIsEmpty(t, client, queueURL) {
		t.Error("el mensaje inválido debió descartarse")
	}
}
