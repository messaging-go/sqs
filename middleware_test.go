package sqs_test

import (
	"context"
	"testing"

	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/messaging-go/sqs"
	"github.com/messaging-go/sqs/test/mocks"
)

const queueURL = "https://sqs.local/000000000000/test-queue"

func inputFactory(waitTimeSeconds int32) func(ctx context.Context) *awssqs.ReceiveMessageInput {
	return func(_ context.Context) *awssqs.ReceiveMessageInput {
		return &awssqs.ReceiveMessageInput{
			QueueUrl:        new(queueURL),
			WaitTimeSeconds: waitTimeSeconds,
		}
	}
}

func neverCalled(t *testing.T) func(ctx context.Context, item *types.Message) error {
	t.Helper()

	return func(_ context.Context, _ *types.Message) error {
		t.Fatal("next should not be called")

		return nil
	}
}

func TestHandler_Process(t *testing.T) {
	t.Parallel()
	t.Run("returns a wrapped error if receiving fails and does not call next", func(t *testing.T) {
		t.Parallel()
		mockClient := mocks.NewMockClient(gomock.NewController(t))
		mockClient.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)

		middleware := sqs.New(mockClient, inputFactory(0))
		err := middleware.Process(t.Context(), nil, neverCalled(t))
		require.ErrorIs(t, err, assert.AnError)
		require.ErrorContains(t, err, "failed to receive message from sqs")
	})
	t.Run("returns nil if there are no messages and does not call next", func(t *testing.T) {
		t.Parallel()
		mockClient := mocks.NewMockClient(gomock.NewController(t))
		mockClient.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(&awssqs.ReceiveMessageOutput{}, nil)

		middleware := sqs.New(mockClient, inputFactory(0))
		require.NoError(t, middleware.Process(t.Context(), nil, neverCalled(t)))
	})
	t.Run("defaults WaitTimeSeconds to 5 when it is not set", func(t *testing.T) {
		t.Parallel()
		mockClient := mocks.NewMockClient(gomock.NewController(t))
		mockClient.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, input *awssqs.ReceiveMessageInput, _ ...func(*awssqs.Options)) (
				*awssqs.ReceiveMessageOutput, error,
			) {
				assert.Equal(t, int32(5), input.WaitTimeSeconds)
				assert.Equal(t, queueURL, *input.QueueUrl)

				return &awssqs.ReceiveMessageOutput{}, nil
			})

		middleware := sqs.New(mockClient, inputFactory(0))
		require.NoError(t, middleware.Process(t.Context(), nil, neverCalled(t)))
	})
	t.Run("keeps WaitTimeSeconds when it is set", func(t *testing.T) {
		t.Parallel()
		mockClient := mocks.NewMockClient(gomock.NewController(t))
		mockClient.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, input *awssqs.ReceiveMessageInput, _ ...func(*awssqs.Options)) (
				*awssqs.ReceiveMessageOutput, error,
			) {
				assert.Equal(t, int32(20), input.WaitTimeSeconds)

				return &awssqs.ReceiveMessageOutput{}, nil
			})

		middleware := sqs.New(mockClient, inputFactory(20))
		require.NoError(t, middleware.Process(t.Context(), nil, neverCalled(t)))
	})
	t.Run("calls next for every message in order and deletes each one", func(t *testing.T) {
		t.Parallel()
		mockClient := mocks.NewMockClient(gomock.NewController(t))
		mockClient.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(&awssqs.ReceiveMessageOutput{
			Messages: []types.Message{
				{Body: new("first"), ReceiptHandle: new("handle-1")},
				{Body: new("second"), ReceiptHandle: new("handle-2")},
			},
		}, nil)

		var deleted []string

		mockClient.EXPECT().DeleteMessage(gomock.Any(), gomock.Any()).Times(2).DoAndReturn(
			func(_ context.Context, input *awssqs.DeleteMessageInput, _ ...func(*awssqs.Options)) (
				*awssqs.DeleteMessageOutput, error,
			) {
				assert.Equal(t, queueURL, *input.QueueUrl)

				deleted = append(deleted, *input.ReceiptHandle)

				return &awssqs.DeleteMessageOutput{}, nil
			})

		var processed []*types.Message

		middleware := sqs.New(mockClient, inputFactory(0))
		require.NoError(t, middleware.Process(t.Context(), nil, func(_ context.Context, item *types.Message) error {
			processed = append(processed, item)

			return nil
		}))

		require.Len(t, processed, 2)
		assert.Equal(t, "first", *processed[0].Body)
		assert.Equal(t, "second", *processed[1].Body)
		assert.Equal(t, []string{"handle-1", "handle-2"}, deleted)
	})
	t.Run("does not delete a message whose processing failed and continues with the rest", func(t *testing.T) {
		t.Parallel()
		mockClient := mocks.NewMockClient(gomock.NewController(t))
		mockClient.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(&awssqs.ReceiveMessageOutput{
			Messages: []types.Message{
				{Body: new("fails"), ReceiptHandle: new("handle-1")},
				{Body: new("succeeds"), ReceiptHandle: new("handle-2")},
			},
		}, nil)
		mockClient.EXPECT().DeleteMessage(gomock.Any(), gomock.Any()).Times(1).DoAndReturn(
			func(_ context.Context, input *awssqs.DeleteMessageInput, _ ...func(*awssqs.Options)) (
				*awssqs.DeleteMessageOutput, error,
			) {
				assert.Equal(t, "handle-2", *input.ReceiptHandle)

				return &awssqs.DeleteMessageOutput{}, nil
			})

		calls := 0

		middleware := sqs.New(mockClient, inputFactory(0))
		require.NoError(t, middleware.Process(t.Context(), nil, func(_ context.Context, item *types.Message) error {
			calls++

			if *item.Body == "fails" {
				return assert.AnError
			}

			return nil
		}))
		assert.Equal(t, 2, calls)
	})
	t.Run("returns a wrapped error if deleting fails", func(t *testing.T) {
		t.Parallel()
		mockClient := mocks.NewMockClient(gomock.NewController(t))
		mockClient.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(&awssqs.ReceiveMessageOutput{
			Messages: []types.Message{{Body: new("body"), ReceiptHandle: new("handle-1")}},
		}, nil)
		mockClient.EXPECT().DeleteMessage(gomock.Any(), gomock.Any()).Return(nil, assert.AnError)

		middleware := sqs.New(mockClient, inputFactory(0))
		err := middleware.Process(t.Context(), nil, func(_ context.Context, _ *types.Message) error {
			return nil
		})
		require.ErrorIs(t, err, assert.AnError)
		require.ErrorContains(t, err, "failed to delete message from sqs")
	})
	t.Run("deletes with a context that is not cancelled when the parent context is", func(t *testing.T) {
		t.Parallel()
		mockClient := mocks.NewMockClient(gomock.NewController(t))
		mockClient.EXPECT().ReceiveMessage(gomock.Any(), gomock.Any()).Return(&awssqs.ReceiveMessageOutput{
			Messages: []types.Message{{Body: new("body"), ReceiptHandle: new("handle-1")}},
		}, nil)
		mockClient.EXPECT().DeleteMessage(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ *awssqs.DeleteMessageInput, _ ...func(*awssqs.Options)) (
				*awssqs.DeleteMessageOutput, error,
			) {
				require.NoError(t, ctx.Err())

				return &awssqs.DeleteMessageOutput{}, nil
			})

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		middleware := sqs.New(mockClient, inputFactory(0))
		require.NoError(t, middleware.Process(ctx, nil, func(ctx context.Context, _ *types.Message) error {
			// simulate a shutdown signal arriving after the message was processed successfully.
			cancel()
			require.Error(t, ctx.Err())

			return nil
		}))
	})
}
