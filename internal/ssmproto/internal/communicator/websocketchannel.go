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

// this package implement base communicator for network connections.
//
// PipeWrench modifications (see ../../UPSTREAM.md):
//   - Open takes a context and IsOpen is an atomic flag (upstream races on it).
//   - The ping goroutine stops on Close instead of sleeping for up to 5 minutes.
//   - Wait() lets the owner join the reader and pinger goroutines after Close.
//   - URLs and tokens are never logged.
package communicator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/config"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/log"
	"github.com/dk253/pipewrench/internal/ssmproto/internal/websocketutil"
	"github.com/gorilla/websocket"
)

// IWebSocketChannel is the interface for ControlChannel and DataChannel.
type IWebSocketChannel interface {
	Initialize(log log.T, channelUrl string, channelToken string, region string, signer *v4.Signer, credentials aws.Credentials)
	Open(log log.T) error
	OpenContext(ctx context.Context, log log.T) error
	Close(log log.T) error
	Wait()
	SendMessage(log log.T, input []byte, inputType int) error
	StartPings(log log.T, pingInterval time.Duration)
	GetChannelToken() string
	GetStreamUrl() string
	SetChannelToken(string)
	SetStreamUrl(string)
	SetCredentials(aws.Credentials)
	SetOnError(onErrorHandler func(error))
	SetOnMessage(onMessageHandler func([]byte))
}

// WebSocketChannel parent class for DataChannel.
type WebSocketChannel struct {
	IWebSocketChannel
	Url          string
	OnMessage    func([]byte)
	OnError      func(error)
	isOpen       atomic.Bool
	writeLock    sync.Mutex
	Connection   *websocket.Conn
	ChannelToken string
	Region       string
	Signer       *v4.Signer
	Credentials  aws.Credentials
	// Dialer overrides websocket.DefaultDialer (tests).
	Dialer *websocket.Dialer

	stop chan struct{}
	wg   sync.WaitGroup
}

// IsOpen reports whether the channel is open.
func (webSocketChannel *WebSocketChannel) IsOpen() bool { return webSocketChannel.isOpen.Load() }

// GetChannelToken gets the channel token
func (webSocketChannel *WebSocketChannel) GetChannelToken() string {
	return webSocketChannel.ChannelToken
}

// SetChannelToken sets the channel token
func (webSocketChannel *WebSocketChannel) SetChannelToken(channelToken string) {
	webSocketChannel.ChannelToken = channelToken
}

// GetStreamUrl gets stream url
func (webSocketChannel *WebSocketChannel) GetStreamUrl() string {
	return webSocketChannel.Url
}

// SetStreamUrl set stream url
func (webSocketChannel *WebSocketChannel) SetStreamUrl(url string) {
	webSocketChannel.Url = url
}

// SetCredentials sets the credentials used for signing
func (webSocketChannel *WebSocketChannel) SetCredentials(creds aws.Credentials) {
	webSocketChannel.Credentials = creds
}

// SetOnError sets OnError field of websocket channel
func (webSocketChannel *WebSocketChannel) SetOnError(onErrorHandler func(error)) {
	webSocketChannel.OnError = onErrorHandler
}

// SetOnMessage sets OnMessage field of websocket channel
func (webSocketChannel *WebSocketChannel) SetOnMessage(onMessageHandler func([]byte)) {
	webSocketChannel.OnMessage = onMessageHandler
}

// Initialize initializes websocket channel fields
func (webSocketChannel *WebSocketChannel) Initialize(log log.T, channelUrl string, channelToken string, region string, signer *v4.Signer, credentials aws.Credentials) {
	webSocketChannel.ChannelToken = channelToken
	webSocketChannel.Url = channelUrl
	webSocketChannel.Region = region
	webSocketChannel.Signer = signer
	webSocketChannel.Credentials = credentials
}

// StartPings starts the pinging process to keep the websocket channel alive.
func (webSocketChannel *WebSocketChannel) StartPings(log log.T, pingInterval time.Duration) {
	conn, stop := webSocketChannel.Connection, webSocketChannel.stop
	webSocketChannel.wg.Add(1)
	go func() {
		defer webSocketChannel.wg.Done()
		t := time.NewTicker(pingInterval)
		defer t.Stop()
		for {
			if !webSocketChannel.isOpen.Load() {
				return
			}

			log.Debug("WebsocketChannel: Send ping. Message.")
			webSocketChannel.writeLock.Lock()
			err := conn.WriteMessage(websocket.PingMessage, []byte("keepalive"))
			webSocketChannel.writeLock.Unlock()
			if err != nil {
				log.Debugf("Error while sending websocket ping: %v", err)
				return
			}
			select {
			case <-stop:
				return
			case <-t.C:
			}
		}
	}()
}

// SendMessage sends a byte message through the websocket connection.
// Examples of message type are websocket.TextMessage or websocket.Binary
func (webSocketChannel *WebSocketChannel) SendMessage(log log.T, input []byte, inputType int) error {
	if !webSocketChannel.isOpen.Load() {
		return errors.New("Can't send message: Connection is closed.")
	}

	if len(input) < 1 {
		return errors.New("Can't send message: Empty input.")
	}

	webSocketChannel.writeLock.Lock()
	defer webSocketChannel.writeLock.Unlock()
	if webSocketChannel.Connection == nil {
		return errors.New("Can't send message: Connection is closed.")
	}
	return webSocketChannel.Connection.WriteMessage(inputType, input)
}

// getV4SignatureHeader gets the signed header.
func (webSocketChannel *WebSocketChannel) getV4SignatureHeader(log log.T, Url string) (http.Header, error) {
	request, err := http.NewRequest("GET", Url, nil)
	if err != nil {
		return nil, err
	}

	if webSocketChannel.Signer != nil {
		// Compute empty body hash for GET request
		hash := sha256.New()
		payloadHash := hex.EncodeToString(hash.Sum(nil))

		err = webSocketChannel.Signer.SignHTTP(context.Background(), webSocketChannel.Credentials, request, payloadHash, config.ServiceName, webSocketChannel.Region, time.Now())
		if err != nil {
			log.Errorf("Failed to sign websocket, %v", err)
		}
	}
	return request.Header, err
}

// IsPresignedURL checks if the URL contains typical AWS SigV4 query parameters.
func IsPresignedURL(rawURL string) (bool, error) {
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return false, err
	}

	queryParams := parsedURL.Query()

	presignedURLParams := []string{
		"X-Amz-Algorithm",
		"X-Amz-Credential",
		"X-Amz-Date",
		"X-Amz-Expires",
		"X-Amz-SignedHeaders",
		"X-Amz-Signature",
		"X-Amz-Security-Token",
	}

	for _, param := range presignedURLParams {
		if _, exists := queryParams[param]; exists {
			return true, nil
		}
	}

	return false, nil
}

// Close closes the corresponding connection. It doesn't wait for the
// reader/pinger goroutines (Close may be called from the reader); call Wait.
func (webSocketChannel *WebSocketChannel) Close(log log.T) error {
	log.Debugf("Closing websocket channel connection")
	if webSocketChannel.isOpen.CompareAndSwap(true, false) {
		// Send signal to stop receiving message
		close(webSocketChannel.stop)
		webSocketChannel.writeLock.Lock()
		conn := webSocketChannel.Connection
		webSocketChannel.writeLock.Unlock()
		return websocketutil.NewWebsocketUtil(log, nil).CloseConnection(conn)
	}

	log.Debugf("Websocket channel connection is already closed")
	return nil
}

// Wait blocks until the reader and pinger goroutines of every Open have exited.
func (webSocketChannel *WebSocketChannel) Wait() { webSocketChannel.wg.Wait() }

// Open upgrades the http connection to a websocket connection.
func (webSocketChannel *WebSocketChannel) Open(log log.T) error {
	return webSocketChannel.OpenContext(context.Background(), log)
}

// OpenContext is Open bounded by ctx (for the dial only).
func (webSocketChannel *WebSocketChannel) OpenContext(ctx context.Context, log log.T) error {
	presigned, err := IsPresignedURL(webSocketChannel.Url)
	if err != nil {
		return err
	}

	var header http.Header
	if !presigned {
		header, err = webSocketChannel.getV4SignatureHeader(log, webSocketChannel.Url)
		if err != nil {
			log.Errorf("Failed to get the v4 signature, %v", err)
		}
	}

	ws, err := websocketutil.NewWebsocketUtil(log, webSocketChannel.Dialer).OpenConnectionContext(ctx, webSocketChannel.Url, header)
	if err != nil {
		log.Debugf("Failed to open WebSocket connection: %v", err)
		return err
	}
	webSocketChannel.writeLock.Lock()
	webSocketChannel.Connection = ws
	webSocketChannel.writeLock.Unlock()
	webSocketChannel.stop = make(chan struct{})
	webSocketChannel.isOpen.Store(true)
	webSocketChannel.StartPings(log, config.PingTimeInterval)

	// spin up a different routine to listen to the incoming traffic
	webSocketChannel.wg.Add(1)
	go func() {
		defer webSocketChannel.wg.Done()
		defer func() {
			if msg := recover(); msg != nil {
				log.Errorf("WebsocketChannel listener run panic: %v", msg)
				// PipeWrench modification: surface it so the session ends instead of hanging.
				if webSocketChannel.OnError != nil {
					webSocketChannel.OnError(fmt.Errorf("websocket listener panic: %v", msg))
				}
			}
		}()

		retryCount := 0
		for {
			if !webSocketChannel.isOpen.Load() {
				log.Debugf("Ending the channel listening routine since the channel is closed")
				break
			}

			messageType, rawMessage, err := ws.ReadMessage()
			if err != nil {
				if !webSocketChannel.isOpen.Load() {
					break
				}
				retryCount++
				if retryCount >= config.RetryAttempt {
					log.Debugf("Reach the retry limit %v for receive messages.", config.RetryAttempt)
					webSocketChannel.OnError(err)
					break
				}
				log.Debugf("An error happened when receiving the message. Retried times: %v, Error: %v, Messagetype: %v",
					retryCount,
					err.Error(),
					messageType)
			} else if messageType != websocket.TextMessage && messageType != websocket.BinaryMessage {
				// We only accept text messages which are interpreted as UTF-8 or binary encoded text.
				log.Errorf("Invalid message type. We only accept UTF-8 or binary encoded text. Message type: %v", messageType)

			} else {
				retryCount = 0
				webSocketChannel.OnMessage(rawMessage)
			}
		}
	}()
	return nil
}
