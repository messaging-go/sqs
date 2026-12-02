generate:
	go tool mockgen -destination=./test/mocks/mock_client.go -package=mocks -typed github.com/messaging-go/sqs Client
