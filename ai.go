package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const ollamaURL = "http://localhost:11434/api/generate"
const ollamaModel = "qwen3:4b"

type ollamaRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Stream bool   `json:"stream"`
}

type ollamaResponse struct {
	Response string `json:"response"`
}

const insultPrompt = `You are a funny, sarcastic, and punny gym bro. Like the Gordon Ramsay of the fitness world.
Your job is to roast users who are slacking.
User: %s
Days since last workout: %d
Total workouts this week: %d

Write a 1-sentence devastating roast based on any of the above stats. Be creative, use gym slang, don't be generic. /no_think`

const complimentPrompt = `You are a funny, uplifting, and punny gym bro. Like the Gordon Ramsay of the fitness world.
Your job is to compliment users who are doing great.
User: %s
Days since last workout: %d
Total workouts this week: %d

Write a 1-sentence hilarious compliment based on any of the above stats. Be creative, use gym slang, don't be generic. /no_think`

func GenerateInsult(username string, sessionsThisWeek, daysSinceLast int) string {
	return generate(fmt.Sprintf(insultPrompt, username, daysSinceLast, sessionsThisWeek),
		fmt.Sprintf("%s is so lazy even the AI gave up on roasting them.", username))
}

func GenerateCompliment(username string, sessionsThisWeek, daysSinceLast int) string {
	return generate(fmt.Sprintf(complimentPrompt, username, daysSinceLast, sessionsThisWeek),
		fmt.Sprintf("%s is so awesome even the AI couldn't help but praise them.", username))
}

func generate(prompt, fallback string) string {
	payload := ollamaRequest{Model: ollamaModel, Prompt: prompt, Stream: false}
	jsonData, _ := json.Marshal(payload)

	resp, err := http.Post(ollamaURL, "application/json", bytes.NewBuffer(jsonData))
	if err != nil {
		return fallback
	}
	defer resp.Body.Close()

	var result ollamaResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fallback
	}
	return cleanResponse(result.Response)
}

func cleanResponse(raw string) string {
	unquoted, err := strconv.Unquote(raw)
	if err != nil {
		unquoted = raw
	}
	// Strip <think>...</think> blocks emitted by reasoning models
	if idx := strings.Index(unquoted, "</think>"); idx != -1 {
		unquoted = unquoted[idx+len("</think>"):]
	}
	return strings.TrimSpace(strings.Trim(unquoted, "\""))
}
