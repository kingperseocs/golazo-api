//go:build integration

package queue_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/kingperseocs/reyperseobet-backend/internal/platform/queue"
)

// newTestQueue crea una cola nueva solo para este test y la borra al final.
func newTestQueue(t *testing.T) (*sqs.Client, string) {
	t.Helper()
	endpoint := os.Getenv("SQS_ENDPOINT")
	if endpoint == "" {
		t.Skip("SQS_ENDPOINT no está definido: ¿está LocalStack encendido?")
	}
	ctx := context.Background()

	client, err := queue.NewSQSClient(ctx, queue.Config{Region: "us-east-1", Endpoint: endpoint})
	if err != nil {
		t.Fatalf("crear cliente: %v", err)
	}

	name := fmt.Sprintf("golazo-test-%d", time.Now().UnixNano())
	out, err := client.CreateQueue(ctx, &sqs.CreateQueueInput{
		QueueName: aws.String(name),
		// 1 segundo en vez de 30: un mensaje no borrado reaparece rápido y el test no espera tanto.
		Attributes: map[string]string{"VisibilityTimeout": "1"},
	})
	if err != nil {
		t.Fatalf("crear cola de prueba: %v", err)
	}
	queueURL := aws.ToString(out.QueueUrl)

	t.Cleanup(func() {
		if _, err := client.DeleteQueue(context.Background(), &sqs.DeleteQueueInput{QueueUrl: aws.String(queueURL)}); err != nil {
			t.Errorf("borrar cola de prueba: %v", err)
		}
	})
	return client, queueURL
}

func TestPublisher_PublicaYSeRecibe(t *testing.T) {
	client, queueURL := newTestQueue(t)
	ctx := context.Background()

	publisher := queue.NewPublisher(client, queueURL)
	if err := publisher.PublishSettleBet(ctx, "apuesta-123"); err != nil {
		t.Fatalf("PublishSettleBet: %v", err)
	}

	// Leer como lo hará el worker.
	out, err := client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:            aws.String(queueURL),
		MaxNumberOfMessages: 1,
		WaitTimeSeconds:     2,
	})
	if err != nil {
		t.Fatalf("ReceiveMessage: %v", err)
	}
	if len(out.Messages) != 1 {
		t.Fatalf("mensajes recibidos = %d, se esperaba 1", len(out.Messages))
	}

	var msg queue.SettleBetMessage
	if err := json.Unmarshal([]byte(aws.ToString(out.Messages[0].Body)), &msg); err != nil {
		t.Fatalf("el mensaje no es JSON válido: %v", err)
	}
	if msg.BetID != "apuesta-123" {
		t.Errorf("bet_id = %q, se esperaba apuesta-123", msg.BetID)
	}
}
