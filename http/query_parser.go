package http

import (
	"errors"

	"github.com/gorilla/schema"

	"github.com/osbits/gorgany/v2/app/core"
	error2 "github.com/osbits/gorgany/v2/err"
)

type QueryParser struct {
	message core.HttpMessage
}

func (p *QueryParser) Parse(arg interface{}) error {
	// Query says nothing of what was wrong with a query string it could not parse.
	if request, ok := p.message.Request().(*HTTPRequestScope); ok {
		if err := request.parseQuery(); err != nil {
			return error2.NewInputBodyParseError("", "query string", err)
		}
	}
	queryParams := p.message.Request().Query()
	if queryParams == nil {
		return error2.NewInputBodyParseError("", "query string", errors.New("the query string could not be parsed"))
	}

	err := formBinder.initStruct(arg, queryParams.AsMap())
	if err != nil {
		validationErrors := make(error2.ValidationErrors, 0)
		if errors.As(err, &schema.MultiError{}) {
			multiError := err.(schema.MultiError)
			for key, err := range multiError {
				validationErrors.AddValidationError(error2.ValidationError{
					Field: sanitizeFieldName(key),
					Err:   err.Error(),
				})
			}
		} else {
			checkAndAddIfValidationError(err, &validationErrors)
		}
		return &validationErrors
	}

	return nil
}
