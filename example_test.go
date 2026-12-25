package penready_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/emre-aydin/penready"
)

func ExampleConvert() {
	src := `<label>Name <input name="name"></label> <div data-signature="customer"></div>`
	var pdf bytes.Buffer
	if err := penready.Convert(&pdf, strings.NewReader(src), penready.Options{}); err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("%s\n", pdf.Bytes()[:4])
	// Output: %PDF
}

func ExampleError() {
	err := penready.Convert(&bytes.Buffer{}, strings.NewReader("<video></video><canvas></canvas>"), penready.Options{})
	if e, ok := errors.AsType[*penready.Error](err); ok {
		fmt.Println(len(e.Problems), "problems")
	}
	// Output: 2 problems
}
