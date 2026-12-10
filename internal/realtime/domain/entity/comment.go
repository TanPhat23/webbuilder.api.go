package entity

// Comments are now modeled by CommentThread and CommentMessage in the primary API service.
// Real-time broadcasts carry compact JSON comment events over project WebSocket rooms without loading rows per element.
