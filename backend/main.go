package main


import (
    "net/http"

    "github.com/gin-gonic/gin"
)

type ProgLanguage struct{
	Languages string 'json:languages'
}

var ProgLanguages = []ProgLanguage{
	{Languages: "C"},
	{Languages: "Go"},
	{Languages: "Rust"},
}

func getProgrammingLanaguages(c *gin.Context) {
	c.IndentedJSON(http.StatusOK, ProgLanguages)
}

func main() {
	router := gin.Default()
    router.GET("/api/languages", getProgrammingLanaguages)

    router.Run("localhost:8080")
}