// Package queue conecta Golazo con Amazon SQS (o LocalStack en desarrollo).
package queue

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// SettleBetMessage es el mensaje "liquida esta apuesta". Es el contrato entre
// quien publica (la API) y quien consume (el worker): los dos usan este struct.
type SettleBetMessage struct {
	BetID string `json:"bet_id"`
}

// Config dice cómo conectarse a SQS.
type Config struct {
	Region   string
	Endpoint string // vacío en AWS real; "http://localhost:4566" con LocalStack
}

// NewSQSClient crea el cliente de SQS.
//
// Con Endpoint (LocalStack) usa credenciales de prueba fijas: así nunca se
// envían las credenciales reales de AWS que pueda tener la máquina.
func NewSQSClient(ctx context.Context, cfg Config) (*sqs.Client, error) {
	opts := []func(*config.LoadOptions) error{config.WithRegion(cfg.Region)}
	if cfg.Endpoint != "" {
		opts = append(opts, config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		))
	}

	awsCfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("cargar configuración de AWS: %w", err)
	}

	return sqs.NewFromConfig(awsCfg, func(o *sqs.Options) {
		if cfg.Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
		}
	}), nil
}

// Publisher publica mensajes de liquidación en una cola.
type Publisher struct {
	client   *sqs.Client
	queueURL string
}

// NewPublisher crea un publicador para la cola indicada.
func NewPublisher(client *sqs.Client, queueURL string) *Publisher {
	return &Publisher{client: client, queueURL: queueURL}
}

// PublishSettleBet deja en la cola el mensaje "liquida la apuesta betID".
func (p *Publisher) PublishSettleBet(ctx context.Context, betID string) error {
	body, err := json.Marshal(SettleBetMessage{BetID: betID})
	if err != nil {
		return fmt.Errorf("armar mensaje: %w", err)
	}

	_, err = p.client.SendMessage(ctx, &sqs.SendMessageInput{
		QueueUrl:    aws.String(p.queueURL),
		MessageBody: aws.String(string(body)),
	})
	if err != nil {
		return fmt.Errorf("publicar liquidación de la apuesta %s: %w", betID, err)
	}
	return nil
}
