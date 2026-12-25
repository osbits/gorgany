package validator

import (
	"testing"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type siblingBuyer struct {
	Email string `json:"buyer_email" scheme:"buyer_email" validate:"required,email"`
	Note  string `json:"note" scheme:"note"`
}

type siblingSeller struct {
	Email string `json:"seller_email" scheme:"seller_email" validate:"required,email"`
	siblingNote
}

type siblingNote struct {
	// Note has the wire name of the buyer's, so a body never reaches it.
	Note string `json:"note" scheme:"note" validate:"required"`
}

type siblingsDto struct {
	siblingBuyer
	siblingSeller
}

type siblingWrapper struct {
	siblingSeller
}

type siblingsAtTwoDepthsDto struct {
	siblingBuyer
	siblingWrapper
}

// siblingFormOnly has the JSON name of siblingBuyer's Email and a form name of its own.
type siblingFormOnly struct {
	Email string `json:"buyer_email" scheme:"copy_to" validate:"required,email"`
}

type siblingsInAFormDto struct {
	siblingBuyer
	siblingFormWrapper
}

type siblingFormWrapper struct {
	siblingFormOnly
}

type siblingHidden struct {
	Email string `json:"-" scheme:"-" validate:"required"`
}

type siblingHiddenEmbed struct {
	siblingBuyer
	siblingHidden
	siblingSeller `json:"-" scheme:"-"`
}

type siblingUntaggedA struct {
	City string `validate:"required"`
}

type siblingUntaggedB struct {
	City string `json:"City" scheme:"City" validate:"required"`
	Zip  string `validate:"required"`
}

type siblingsUntaggedDto struct {
	siblingUntaggedA
	siblingUntaggedB
}

// TestTheRulesOfASiblingEmbedApply: a field was left out of validation when an embedded struct
// before its own had one of the same Go name. A request sets both when their wire names differ, so
// the second one arrived unchecked.
func TestTheRulesOfASiblingEmbedApply(t *testing.T) {
	v := newValidator(t)
	good := siblingBuyer{Email: "a@example.com"}

	found := errorsFor(t, v, siblingsDto{siblingBuyer: good, siblingSeller: siblingSeller{Email: "x"}})
	assert.Contains(t, found, "seller_email")
	assert.Len(t, found, 1)

	found = errorsFor(t, v, siblingsAtTwoDepthsDto{siblingBuyer: good,
		siblingWrapper: siblingWrapper{siblingSeller{Email: "x"}}})
	assert.Contains(t, found, "seller_email", "also when it is embedded deeper")
	assert.Len(t, found, 1)

	inAForm := siblingsInAFormDto{siblingBuyer: good, siblingFormWrapper: siblingFormWrapper{siblingFormOnly{Email: "x"}}}
	found = errorsFor(t, v, struct {
		siblingsInAFormDto
		fromAForm
	}{siblingsInAFormDto: inAForm})
	assert.Len(t, found, 1, "a form reaches it")
	require.NoError(t, v.ValidateStruct(struct {
		siblingsInAFormDto
		fromJSON
	}{siblingsInAFormDto: inAForm}), "a JSON body does not")
	require.NoError(t, v.ValidateStruct(inAForm), "and of one that does not say how it is read, it is not known")
}

type fromJSON struct{}

func (fromJSON) ContentType() core.ContentType { return core.ApplicationJson }

type fromAForm struct{}

func (*fromAForm) ContentType() core.ContentType { return core.MultipartFormData }

type fromAQuery struct{}

func (fromAQuery) ContentType() core.ContentType { return core.Query }

type buyerID struct {
	UserID string `json:"user_id" scheme:"user_id" validate:"required"`
}

type sellerID struct {
	UserID string `json:"user_id" validate:"required"`
}

type theSeller struct{ sellerID }

type buyerName struct {
	Name string `json:"buyer_name" scheme:"name" validate:"required"`
}

type sellerName struct {
	Name string `json:"seller_name" scheme:"name" validate:"required"`
}

type theSellersName struct{ sellerName }

type nameInAForm struct {
	Name string `scheme:"form_name" validate:"required"`
}

type avatarUpload struct {
	File core.IFile `scheme:"avatar"`
}

type documentUpload struct {
	File core.IFile `scheme:"document" validate:"required"`
}

type theDocument struct{ documentUpload }

type hiddenMail struct {
	email string
}

type buyerMail struct {
	Email string `json:"buyer"`
}

type anotherMail struct {
	Email string `json:"email" validate:"required"`
}

// TestARuleNoRequestCanMeetIsNotApplied: a DTO is read by the json tags or by the scheme tags. A field
// was held to have a name of its own if it had one in either, and every request was refused.
func TestARuleNoRequestCanMeetIsNotApplied(t *testing.T) {
	v := newValidator(t)

	assert.NoError(t, v.ValidateStruct(&struct {
		buyerID
		theSeller
		fromJSON
	}{buyerID: buyerID{"7"}}))
	assert.NoError(t, v.ValidateStruct(&struct {
		buyerName
		theSellersName
		fromAQuery
	}{buyerName: buyerName{"a"}}))
	assert.NoError(t, v.ValidateStruct(&struct {
		buyerName
		nameInAForm
		fromJSON
	}{buyerName: buyerName{"a"}}), "it has no name in JSON")
	assert.NoError(t, v.ValidateStruct(struct {
		buyerName
		*fromJSON
	}{buyerName: buyerName{"a"}}), "a ContentType that cannot be called")

	assert.NoError(t, v.ValidateStruct(&struct {
		avatarUpload
		theDocument
		fromAForm
	}{}), "an upload goes to the first field of its Go name")
	assert.NoError(t, v.ValidateStruct(&struct {
		buyerMail
		hiddenMail
		anotherMail
		fromJSON
	}{hiddenMail: hiddenMail{email: ""}}), "the binder lets an unexported field take the name")

	assert.Error(t, v.ValidateStruct(&struct {
		buyerName
		theSellersName
		fromJSON
	}{buyerName: buyerName{"a"}}))
	assert.Error(t, v.ValidateStruct(&struct {
		buyerName
		nameInAForm
		fromAForm
	}{buyerName: buyerName{"a"}}))
}

// TestAFieldNoRequestReachesIsStillLeftOut: the binder fills in the first field on a wire name only.
// The rules of the others could not be met by any request.
func TestAFieldNoRequestReachesIsStillLeftOut(t *testing.T) {
	v := newValidator(t)
	buyer := siblingBuyer{Email: "a@example.com"}

	require.NoError(t, v.ValidateStruct(siblingsDto{
		siblingBuyer: buyer, siblingSeller: siblingSeller{Email: "b@example.com"}}))
	require.NoError(t, v.ValidateStruct(siblingHiddenEmbed{siblingBuyer: buyer}))

	excluded, err := v.overriddenFields(siblingsUntaggedDto{})
	require.NoError(t, err)
	assert.Empty(t, excluded, "city and City are two names to the binder")
}
