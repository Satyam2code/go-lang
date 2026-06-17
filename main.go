ackage main
import "fmt"

func main() {
    priority := "Critical"

    if priority == "Critical" {
        fmt.Println("Page on-call engineer NOW")
    } else if priority == "High" {
        fmt.Println("Add to current sprint")
    } else {
        fmt.Println("Add to backlog")
    }
}