package main

import "testing"

func TestConfirmsClose(t *testing.T) {
	for _, a := range []string{"Yes", "yes", " Evet ", "Kapat", "KAPAT"} {
		if !confirmsClose(a) {
			t.Errorf("%q must close", a)
		}
	}
	for _, a := range []string{"No", "Hayır", "Vazgeç", "", "Error", "Cancel", "Ok"} {
		if confirmsClose(a) {
			t.Errorf("%q must keep the window open", a)
		}
	}
}
