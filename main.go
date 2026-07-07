package main

import "fmt"

func three() {
	fmt.Println("3")
}

func two() {
	fmt.Println("2-start")
	three()
	fmt.Println("2-end")
}

func one() {
	fmt.Println("1-start")
	two()
	fmt.Println("1-end")
}

func main() {
	fmt.Println("Main-start")
	one()
	fmt.Println("Main-end")
}
