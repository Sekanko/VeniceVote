"""Zasady poprawności ankiet i szablonów."""

from venicevote.core.errors import Invalid
from venicevote.polls.models import OptionInput, ParticipantInput, PollInput, VoteRule

MAX_TITLE = 120
MAX_LABEL = 80
MAX_BASIC = 30
MAX_SPECIAL = 10
MAX_PARTICIPANTS = 100
MAX_OBSERVERS = 100
MAX_SPECIAL_SHARE = 99
MAX_MESSAGE = 1000
MAX_USER_ID = 64  # z zapasem: SekankoAuth nadaje UUID


def text(value: str, what: str, limit: int) -> str:
    """Przycina odstępy i pilnuje długości liczonej w znakach."""
    value = value.strip()
    if not value:
        raise Invalid(f"Uzupełnij pole: {what}.")
    if len(value) > limit:
        raise Invalid(f"Za długi tekst ({what}): najwyżej {limit} znaków.")
    return value


def normalize(poll: PollInput, *, template: bool = False) -> PollInput:
    """Sprawdza ankietę i zwraca ją uporządkowaną. Szablon może nie mieć tytułu ani osób."""
    title = "" if template and not poll.title.strip() else text(poll.title, "tytuł", MAX_TITLE)
    options = _options(poll.options)
    basic = sum(option.kind == "basic" for option in options)
    discord = poll.discord
    if discord is not None:
        if not snowflake(discord.guild_id) or not snowflake(discord.channel_id):
            raise Invalid("Wybierz kanał na Discordzie.")
        discord = discord.model_copy(update={"message": clean_message(discord.message)})
    return PollInput(
        title=title,
        options=options,
        vote_rule=_rule(poll.vote_rule, basic),
        participants=_participants(poll.participants, basic),
        public=poll.public,
        discord=discord,
    )


def _options(options: list[OptionInput]) -> list[OptionInput]:
    clean: list[OptionInput] = []
    labels: set[str] = set()
    for option in options:
        label = text(option.label, "nazwa opcji", MAX_LABEL)
        if label.lower() in labels:
            raise Invalid(f"Opcja „{label}” się powtarza.")
        labels.add(label.lower())
        percent = None
        if option.kind == "special":
            percent = option.percent
            if percent is None or not 1 <= percent <= MAX_SPECIAL_SHARE:
                raise Invalid("Opcja specjalna musi mieć od 1 do 99%.")
        elif option.kind != "basic":
            raise Invalid("Nieznany rodzaj opcji.")
        clean.append(OptionInput(label=label, kind=option.kind, percent=percent))
    basic = sum(option.kind == "basic" for option in clean)
    if basic < 2:
        raise Invalid("Dodaj co najmniej 2 opcje zwykłe.")
    if basic > MAX_BASIC or len(clean) - basic > MAX_SPECIAL:
        raise Invalid(f"Najwyżej {MAX_BASIC} opcji zwykłych i {MAX_SPECIAL} specjalnych.")
    if sum(option.percent or 0 for option in clean) > MAX_SPECIAL_SHARE:
        raise Invalid("Opcje specjalne mogą zajmować łącznie najwyżej 99% koła.")
    return clean


def _participants(people: list[ParticipantInput], basic: int) -> list[ParticipantInput]:
    if len(people) > MAX_PARTICIPANTS:
        raise Invalid(f"Najwyżej {MAX_PARTICIPANTS} osób.")
    for person in people:
        if not 1 <= len(person.user_id) <= MAX_USER_ID:  # szablon zapisuje id bez szukania osoby w bazie
            raise Invalid("Nieprawidłowy identyfikator osoby.")
    if len({person.user_id for person in people}) != len(people):
        raise Invalid("Ta sama osoba jest przypisana dwa razy.")
    return [
        ParticipantInput(user_id=person.user_id, vote_rule=person.vote_rule and _rule(person.vote_rule, basic))
        for person in people
    ]


def clean_message(message: str) -> str:
    """Sprawdza własną treść wiadomości na Discorda. Pusta oznacza gotową."""
    message = message.strip()
    if len(message) > MAX_MESSAGE:
        raise Invalid(f"Za długa wiadomość na Discorda: najwyżej {MAX_MESSAGE} znaków.")
    return message


def snowflake(value: str) -> bool:
    """Discord nadaje identyfikatory z samych cyfr."""
    return len(value) <= 20 and value.isascii() and value.isdigit()


def _rule(rule: VoteRule, basic: int) -> VoteRule:
    counts = sorted(set(rule.counts))
    if not counts and not rule.all:
        raise Invalid("Wybierz, ile głosów można oddać.")
    for count in counts:
        if not 1 <= count <= basic:
            raise Invalid(f"Nie da się oddać {count} głosów przy {basic} opcjach.")
    return VoteRule(counts=counts, all=rule.all)


def allows(rule: VoteRule, votes: int, basic: int) -> bool:
    return votes in rule.counts or (rule.all and votes == basic)
