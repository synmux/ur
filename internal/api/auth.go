package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
)

type tokenAnswer struct {
	Token string `json:"by_jwt"`
}

func (answer tokenAnswer) token() (string, error) {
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
