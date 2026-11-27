package main

import (
    "testing"

    "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestFormatAttrValue(t *testing.T) {
    tests := []struct {
        name string
        av   types.AttributeValue
        want string
    }{
        {
            name: "String",
            av:   &types.AttributeValueMemberS{Value: "hello"},
            want: "hello",
        },
        {
            name: "Number",
            av:   &types.AttributeValueMemberN{Value: "123"},
            want: "123",
        },
        {
            name: "Nil",
            av:   nil,
            want: "<nil>",
        },
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            got := formatAttrValue(tt.av)
            if got != tt.want {
                t.Errorf("formatAttrValue(%v) = %q, want %q", tt.av, got, tt.want)
            }
        })
    }
}
