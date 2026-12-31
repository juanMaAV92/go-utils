package errors

const (
	StatusBadRequestCode            = "BAD_REQUEST"
	StatusUnauthorizedCode          = "UNAUTHORIZED"
	StatusForbiddenCode             = "FORBIDDEN"
	StatusNotFoundCode              = "NOT_FOUND"
	StatusMethodNotAllowedCode      = "METHOD_NOT_ALLOWED"
	StatusRequestTimeoutCode        = "REQUEST_TIMEOUT"
	StatusConflictCode              = "CONFLICT"
	StatusUnprocessableEntityCode   = "UNPROCESSABLE_ENTITY"
	StatusRequestEntityTooLargeCode = "REQUEST_ENTITY_TOO_LARGE"
	StatusUnsupportedMediaTypeCode  = "UNSUPPORTED_MEDIA_TYPE"
	StatusTooManyRequestsCode       = "TOO_MANY_REQUESTS"
	StatusInternalServerErrorCode   = "INTERNAL_ERROR"
	StatusBadGatewayCode            = "BAD_GATEWAY"
	StatusServiceUnavailableCode    = "SERVICE_UNAVAILABLE"
	StatusGatewayTimeoutCode        = "GATEWAY_TIMEOUT"

	ValidationErrorCode = "VALIDATION_FAILED"    // 400: it was read, but some fields are not valid
	InvalidRequestCode  = "INVALID_REQUEST_BODY" // 400: it could not be read
)
