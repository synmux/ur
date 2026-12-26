package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
)

// answerError is the refusal that URnetwork puts in an otherwise successful
// answer.
type answerError struct {
	Message string `json:"message"`
}

// refusal returns the error as a Go error, or nil when there is none.
func (answer *answerError) refusal() error {
	if answer == nil {
		return nil
	}
	if answer.Message == "" {
		return &RefusalError{Message: "URnetwork refused the request without saying why"}
	}
	return &RefusalError{Message: answer.Message}
}

type tokenAnswer struct {
	Token string       `json:"by_jwt"`
	Error *answerError `json:"error"`
}

func (answer tokenAnswer) token() (string, error) {
	if err := answer.Error.refusal(); err != nil {
		return "", err
	}
	if answer.Token == "" {
		return "", errors.New("URnetwork accepted the request but sent no sign-in token")
	}
	return answer.Token, nil
}

// RedeemAuthCode exchanges a single-use auth code for a sign-in token.
func (client *Client) RedeemAuthCode(ctx context.Context, authCode string) (string, error) {
	var answer tokenAnswer
	err := client.do(ctx, call{
		method: http.MethodPost,
		path:   "/auth/code-login",
		body: map[string]string{
			"auth_code": authCode,
			// The request id lets a retry collect the answer of a first try
			// that was lost, although the code itself works only once.
			"request_id": uuid.NewString(),
		},
		repeatable: true,
	}, &answer)
	if err != nil {
		return "", err
	}
	return answer.token()
}

// RenewToken exchanges the client's sign-in token for one that lasts longer.
func (client *Client) RenewToken(ctx context.Context) (string, error) {
	var answer tokenAnswer
	err := client.do(ctx, call{method: http.MethodPost, path: "/auth/network-refresh", repeatable: true}, &answer)
	if err != nil {
		return "", err
	}
	return answer.token()
}
