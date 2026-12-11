package queue

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// consistencia vs disponibilidad

// Handler procesa un mensaje de liquidación. Si devuelve un error, el mensaje
// No se borra: reaparece en la cola cuando vence su visibility timeout y se reintenta. Por eso el handler debe ser idempotente
type Handler func(ctx context.Context, msg SettleBetMessage) error

// Consumer lee mensajes de una cola y los reparte entre varios workers
type Consumer struct {
	client         *sqs.Client
	queueURL       string
	workers        int
	handler        Handler
	logger         *slog.Logger
	processTimeout time.Duration
}

// NewConsumer crea un consumidor con un pool de workes goroutines
func NewConsumer(client *sqs.Client, queueURL string, workers int, hanlder Handler, logger *slog.Logger) *Consumer {
	return &Consumer{
		client:         client,
		queueURL:       queueURL,
		workers:        workers,
		handler:        hanlder,
		logger:         logger,
		processTimeout: 25 * time.Second, // menos que el visibility timeout (30 s)
	}
}

// Run lee mensajes hasta que ctx se cancela (control + c). Al apagarse deja nde pedir mensaje nuevos, pero espera a que cada worker termine el que tiene
func (c *Consumer) Run(ctx context.Context) {
	jobs := make(chan types.Message) // sin buffer: un mensaje solo se entrega cuando hay un worker libre

	// 1. Arrancar el pooldel workers
	var wg sync.WaitGroup
	for i := 1; i <= c.workers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for msg := range jobs { // termina cuando se cierra el channel
				c.process(workerID, msg)
			}
		}(i)
	}

	// 3. Al salir: cerrar el channel y esperar a que los workers terminen.
	defer func() {
		close(jobs)
		wg.Wait()
		c.logger.Info("consumidor detenido")
	}()

	// 2. Pedir mensajes  a SQS y repartirlos.
	for {
		out, err := c.client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
			QueueUrl:            aws.String(c.queueURL),
			MaxNumberOfMessages: 10, // El maximo que permite SQS por pedidos
			WaitTimeSeconds:     20, // long polling: espera hasta 20 s si la cola está vacía
		})

		if err != nil {
			if ctx.Err() != nil {
				return // nos pidieron	apagar
			}
			c.logger.Error("No se pudieron recibir mensajes", "error", err)
			select {
			case <-time.After(2 * time.Second): // esperar un poco antes de reintentar
			case <-ctx.Done():
				return
			}
			continue
		}

		for _, msg := range out.Messages {
			select {
			case jobs <- msg: // espera hasta que un worker esté libre
			case <-ctx.Done():
				return //los mensajes no entregados vuelven a la cola solos
			}
		}
	}
}

// process maneja un mensaje: lo decodifica, llama al handler y, solo si salió bien, lo borra de la cola
func (c *Consumer) process(workerID int, msg types.Message) {
	// Contexto propio: si apagamos el worker, el mensaje en curso igual termina
	ctx, cancel := context.WithTimeout(context.Background(), c.processTimeout)
	defer cancel()

	var body SettleBetMessage
	if err := json.Unmarshal([]byte(aws.ToString(msg.Body)), &body); err != nil || body.BetID == "" {
		// Un mensaje mal formado nunca va a funcionar: reintentarlo sería inútil
		c.logger.Error("mensaje inválido,s e descarta", "worker", workerID, "body", aws.ToString(msg.Body))
		c.delete(ctx, msg)
		return
	}

	if err := c.handler(ctx, body); err != nil {
		c.logger.Error("no se pudo procesar el mensaje, se reintentará",
			"worker", workerID, "bet_id", body.BetID, "error", err)
		return // NO se borra SQS lo volverá a entregar
	}

	c.delete(ctx, msg)

}

// delete confirma a SQS que el mensaje ya se procesó.
func (c *Consumer) delete(ctx context.Context, msg types.Message) {
	_, err := c.client.DeleteMessage(ctx, &sqs.DeleteMessageInput{
		QueueUrl:      aws.String(c.queueURL),
		ReceiptHandle: msg.ReceiptHandle,
	})
	if err != nil {
		// No es grave: el mensaje volverá a llegar y el handler es idempotente.
		c.logger.Error("no se pudo borrar el mensaje", "error", err)
	}
}
