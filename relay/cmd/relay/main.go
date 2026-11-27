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
	defaultLocalAPIURL = "http://kaneo:5173/api"
	defaultDBPath      = "/app/data/relay.db"
	listenAddr         = ":8080"
)

func main() {
	st, err := store.Open(env("DB_PATH", defaultDBPath))
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	local := webhook.Endpoint{
		Side:      store.Local,
		Secret:    os.Getenv("LOCAL_WEBHOOK_SECRET"),
		ProjectID: os.Getenv("LOCAL_PROJECT_ID"),
		Client:    kaneo.New(env("LOCAL_KANEO_API_URL", defaultLocalAPIURL), os.Getenv("LOCAL_KANEO_API_KEY")),
	}
	remote := webhook.Endpoint{
		Side:      store.Remote,
		Secret:    os.Getenv("REMOTE_WEBHOOK_SECRET"),
		ProjectID: os.Getenv("REMOTE_PROJECT_ID"),
		Client:    kaneo.New(os.Getenv("REMOTE_KANEO_API_URL"), os.Getenv("REMOTE_KANEO_API_KEY")),
	}
	h := webhook.New(local, remote, st)

	log.Printf("listening on %s", listenAddr)
	log.Fatal(http.ListenAndServe(listenAddr, h.Routes()))
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
