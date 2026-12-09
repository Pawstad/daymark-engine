package response

import "github.com/gin-gonic/gin"

const (
	RequestIDHeader = "X-Request-ID"
	requestIDCtxKey = "daymark.request_id"
)

func SetRequestID(c *gin.Context, id string) {
	c.Set(requestIDCtxKey, id)
	c.Header(RequestIDHeader, id)
}

func GetRequestID(c *gin.Context) string {
	if v, ok := c.Get(requestIDCtxKey); ok {
		if id, ok := v.(string); ok {
			return id
		}
	}
	return ""
}
