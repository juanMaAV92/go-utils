package pagination_test

import (
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/juanMaAV92/go-utils/pagination"
)

func ExampleNewPage() {
	p, err := pagination.FromQuery(url.Values{"page": {"2"}, "limit": {"2"}})
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(p.Limit, p.Offset()) // for the query
	body, _ := json.Marshal(pagination.NewPage([]string{"c", "d"}, 5, p))
	fmt.Println(string(body))
	// Output:
	// 2 2
	// {"data":["c","d"],"meta":{"total":5,"page":2,"limit":2,"last_page":3}}
}

func ExampleNewCursorPage() {
	rows := []int{1, 2, 3} // one more than the limit: there is another page
	page, err := pagination.NewCursorPage(rows, 2, func(id int) int { return id })
	if err != nil {
		fmt.Println(err)
		return
	}
	after, err := pagination.DecodeCursor[int](page.Meta.NextCursor)
	fmt.Println(page.Data, after, err)
	// Output: [1 2] 2 <nil>
}
