"""Invoice totals. Amounts are in cents, so there is no rounding of floats."""


def subtotal(lines):
    """The sum of (quantity, unit price in cents) lines."""
    return sum(quantity * price for quantity, price in lines)


def apply_discount(amount, percent):
    """Take percent off amount."""
    return amount - amount * percent // 100


def total(lines, discount=0, vat=20):
    """What the customer pays: the lines, less the discount, plus VAT."""
    net = apply_discount(subtotal(lines), discount)
    return net + net * vat // 100
