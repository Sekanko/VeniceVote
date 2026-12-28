"""Treść e-maili o zgłoszeniach: temat i wiadomość."""

type Letter = tuple[str, str]


def alert(number: int, category: str, public_url: str) -> Letter:
    """Do administratora."""
    return (
        f"VeniceVote: zgłoszenie nr {number} ({category})",
        f"Nowe zgłoszenie treści czeka na decyzję:\n{public_url}/reports\n\n"
        "Od chwili otrzymania zgłoszenia oczywiście nielegalną treść trzeba usunąć niezwłocznie.\n\n"
        "Gdy zgłoszeń przychodzi bardzo dużo, o części nie piszemy osobno. Wszystkie są na liście.\n",
    )


def receipt(number: int, public_url: str) -> Letter:
    """Potwierdzenie dla zgłaszającego."""
    return (
        f"VeniceVote: przyjęliśmy zgłoszenie nr {number}",
        f"Dzień dobry,\n\npotwierdzamy otrzymanie zgłoszenia treści nr {number}. Rozpatrzy je człowiek, "
        "bez automatów. O decyzji napiszemy na ten adres.\n\nJeśli ktoś podał Twój adres bez Twojej "
        f"wiedzy, odpisz na tę wiadomość.\n\nVeniceVote\n{public_url}\n",
    )


def verdict(number: int, decision: str, removed: bool, statement: str, public_url: str) -> Letter:
    """Decyzja dla zgłaszającego."""
    return (
        f"VeniceVote: decyzja w sprawie zgłoszenia nr {number}",
        f"Dzień dobry,\n\n{_outcome(decision, removed)}\n\nUzasadnienie:\n{statement}\n\n"
        "Decyzję podjął człowiek, bez automatów. Jeśli się z nią nie zgadzasz, w ciągu 6 miesięcy odpisz "
        "na tę wiadomość, a rozpatrzymy sprawę ponownie. Możesz też złożyć skargę do Prezesa Urzędu "
        "Komunikacji Elektronicznej albo pójść do sądu.\n\n"
        f"VeniceVote\n{public_url}/terms\n",
    )


def _outcome(decision: str, removed: bool) -> str:
    if removed:
        return "uznaliśmy Twoje zgłoszenie i usunęliśmy wskazaną treść."
    if decision == "upheld":
        return "uznaliśmy Twoje zgłoszenie."
    return "nie uznaliśmy Twojego zgłoszenia, więc wskazana treść zostaje."
