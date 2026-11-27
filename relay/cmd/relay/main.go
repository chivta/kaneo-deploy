package main

import (
	"log"
	"net/http"
	"os"

	"github.com/chivta/kaneo-deploy/relay/internal/kaneo"
	"github.com/chivta/kaneo-deploy/relay/internal/store"
	"github.com/chivta/kaneo-deploy/relay/internal/webhook"
)

const (
	defaultAPIURL = "http://kaneo:5173/api"
	defaultDBPath = "/app/data/relay.db"
	listenAddr    = ":8080"
)

func main() {
	st, err := store.Open(env("DB_PATH", defaultDBPath))
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	client := kaneo.New(env("KANEO_API_URL", defaultAPIURL), os.Getenv("KANEO_API_KEY"))
	h := webhook.New(os.Getenv("WEBHOOK_SECRET"), client, st)

	log.Printf("listening on %s", listenAddr)
	log.Fatal(http.ListenAndServe(listenAddr, h.Routes()))
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
