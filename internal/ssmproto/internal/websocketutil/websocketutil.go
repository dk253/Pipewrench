// Copyright 2018 Amazon.com, Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may not
// use this file except in compliance with the License. A copy of the
// License is located at
//
// http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
// either express or implied. See the License for the specific language governing
// permissions and limitations under the License.

// Package websocketutil contains methods for interacting with websocket connections.
package websocketutil

import (
	"context"
	"errors"
	"net/http"

	"github.com/dk253/pipewrench/internal/ssmproto/internal/log"
	"github.com/gorilla/websocket"
)

// IWebsocketUtil is the interface for the websocketutil.
type IWebsocketUtil interface {
	OpenConnection(url string, header http.Header) (*websocket.Conn, error)
	CloseConnection(ws websocket.Conn) error
}

// WebsocketUtil struct provides functionality around creating and maintaining websockets.
type WebsocketUtil struct {
	dialer *websocket.Dialer
	log    log.T
}

// NewWebsocketUtil is the factory function for websocketutil.
func NewWebsocketUtil(logger log.T, dialerInput *websocket.Dialer) *WebsocketUtil {

	var websocketUtil *WebsocketUtil

	if dialerInput == nil {
		websocketUtil = &WebsocketUtil{
			dialer: websocket.DefaultDialer,
			log:    logger,
		}
	} else {
		websocketUtil = &WebsocketUtil{
			dialer: dialerInput,
			log:    logger,
		}
	}

	return websocketUtil
}

// OpenConnection opens a websocket connection provided an input url.
func (u *WebsocketUtil) OpenConnection(url string, header http.Header) (*websocket.Conn, error) {
	return u.OpenConnectionContext(context.Background(), url, header)
}

// OpenConnectionContext is OpenConnection bounded by ctx.
//
// PipeWrench modification: context-aware dial; the URL is not logged.
func (u *WebsocketUtil) OpenConnectionContext(ctx context.Context, url string, header http.Header) (*websocket.Conn, error) {

	if header != nil {
		u.log.Debugf("Opening websocket connection with auth header")
	} else {
		u.log.Debugf("Opening websocket connection")
	}

	conn, resp, err := u.dialer.DialContext(ctx, url, header)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if resp != nil {
			u.log.Errorf("Failed to dial websocket, status: %s, err: %s", resp.Status, err)
			// Enhance error message for authorization and request failures
			if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return nil, errors.New("Connection failed: " + resp.Status + ".")
			}
		} else {
			u.log.Errorf("Failed to dial websocket: %s", err)
		}
		return nil, err
	}

	u.log.Debugf("Successfully opened websocket connection")

	return conn, err
}

// CloseConnection closes a websocket connection given the Conn object as input.
func (u *WebsocketUtil) CloseConnection(ws *websocket.Conn) error {

	if ws == nil {
		return errors.New("websocket conn object is nil")
	}

	u.log.Debugf("Closing websocket connection to: %s", ws.RemoteAddr().String())

	err := ws.Close()
	if err != nil {
		u.log.Errorf("Failed to close websocket: %s", err.Error())
		return err
	}

	u.log.Debugf("Successfully closed websocket connection to: %s", ws.RemoteAddr().String())

	return nil
}
