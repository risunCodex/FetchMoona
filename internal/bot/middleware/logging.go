package middleware

import (
	"log"
	"time"

	tele "gopkg.in/telebot.v4"
)

func Logging(handler tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		start := time.Now()

		var userID int64
		var username string
		var msgType string

		if c.Message() != nil {
			userID = c.Sender().ID
			username = c.Sender().Username
			msgType = "message"
		} else if c.Callback() != nil {
			userID = c.Sender().ID
			username = c.Sender().Username
			msgType = "callback"
		} else if c.Query() != nil {
			userID = c.Sender().ID
			username = c.Sender().Username
			msgType = "inline"
		}

		err := handler(c)

		log.Printf("[%s] user=%d username=%s duration=%v", msgType, userID, username, time.Since(start))
		return err
	}
}
