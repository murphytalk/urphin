package commands

import (
	"fmt"
	"time"
)

func dtxSince(value string) (time.Time, error) {
	date, err := time.ParseInLocation("20060102", value, time.Local)
	if err != nil || date.Format("20060102") != value {
		return time.Time{}, fmt.Errorf("invalid DTX date %q", value)
	}
	return date, nil
}
