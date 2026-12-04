package sqs

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

type Handler struct {
	client                     Client
	receiveMessageInputFactory func(ctx context.Context) *sqs.ReceiveMessageInput
}

type Client interface {
	ReceiveMessage(
		ctx context.Context,
		input *sqs.ReceiveMessageInput,
		opts ...func(*sqs.Options),
	) (*sqs.ReceiveMessageOutput, error)
	DeleteMessage(
		ctx context.Context,
		input *sqs.DeleteMessageInput,
		opts ...func(*sqs.Options),
	) (*sqs.DeleteMessageOutput, error)
}

const maxDeleteMessageTimeout = 5 * time.Second
const defaultWaitTimeSeconds = 5

func (h Handler) Process(
	ctx context.Context,
	_ *types.Message,
	next func(ctx context.Context, item *types.Message) error,
) error {
	receiveMessageOptions := h.receiveMessageInputFactory(ctx)
	if receiveMessageOptions.WaitTimeSeconds == 0 {
		receiveMessageOptions.WaitTimeSeconds = defaultWaitTimeSeconds
	}

	envelope, err := h.client.ReceiveMessage(ctx, receiveMessageOptions)
	if err != nil {
		return fmt.Errorf("failed to receive message from sqs: %w", err)
	}

	if len(envelope.Messages) == 0 {
		return nil
	}

	for _, message := range envelope.Messages {
		if ctx.Err() != nil {
			return fmt.Errorf("stopped processing batch: %w", ctx.Err())
		}

		err := next(ctx, &message)
		if err != nil {
			// ignore this error, the message will be processed again later.
			// logging or making the message visible again will be responsibility of a different middleware
			// by default we do the least amount of work.
			continue
		}
		// maybe we can also move this into a different middleware in the future
		// where we can retry this step multiple times
		// but for today, I'll keep it as is.
		timeout, cancel := context.WithTimeout(context.WithoutCancel(ctx), maxDeleteMessageTimeout)
		_, err = h.client.DeleteMessage(timeout, &sqs.DeleteMessageInput{
			QueueUrl:      receiveMessageOptions.QueueUrl,
			ReceiptHandle: message.ReceiptHandle,
		})

		cancel()

		if err != nil {
			// return the error this time, because this is a potential issue.
			return fmt.Errorf("failed to delete message from sqs: %w", err)
		}
	}

	return nil
}

func New(client Client, receiveMessageInputFactory func(ctx context.Context) *sqs.ReceiveMessageInput) *Handler {
	return &Handler{
		client:                     client,
		receiveMessageInputFactory: receiveMessageInputFactory,
	}
}
