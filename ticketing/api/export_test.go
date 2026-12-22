package api

// CodedErrors are the errors with a code of their own.
func CodedErrors() []error {
	out := make([]error, len(codes))
	for i := range codes {
		out[i] = codes[i].Err
	}
	return out
}
