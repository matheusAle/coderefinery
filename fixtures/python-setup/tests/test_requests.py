def test_index_is_served(app):
    assert app.get("/") == 200


def test_unknown_path_is_404(app):
    assert app.get("/nope") == 404
