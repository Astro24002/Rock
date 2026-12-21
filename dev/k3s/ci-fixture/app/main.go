package main

import (
	"log"
	"net/http"
	"os"
)

func main() {
	commit, err := os.ReadFile("/source/commit")
	if err != nil {
		log.Fatal(err)
	}
	source, err := os.ReadFile("/source/README")
	if err != nil {
		log.Fatal(err)
	}
	run, err := os.ReadFile("/source/run")
	if err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Source-Commit", string(commit))
		w.Header().Set("X-CI-Run", string(run))
		_, _ = w.Write(source)
	})
	log.Print("fixture listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", nil))
}
