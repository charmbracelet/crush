package pinentry

// promptMessage returns the description of what GPG is asking for.
func promptMessage(kind Kind) string {
	switch kind {
	case KindPIN:
		return "Please enter the PIN for your security key:"
	case KindTouch:
		return "Touch your security key to continue."
	default:
		return "Please enter the passphrase for your GPG key:"
	}
}
