// WebSocket envelope types for Go-RED.
//
// WebSocketMessage and MessageType are generated from the Go backend
// (cmd/go-red/websocket) via `go generate ./internal/dto/...`; do not
// hand-describe their shape here.
export type { WebSocketMessage, MessageType as WebSocketMessageType } from './generated';
